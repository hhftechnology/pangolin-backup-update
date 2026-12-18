package notices

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	draftKeySize     = 32
	maxDraftSize     = 8 << 10
	maxDraftRevision = 1<<53 - 1 // Remain exact in browser JSON.
)

var (
	ErrInvalidDraft = errors.New("invalid notification draft")
	ErrStaleDraft   = errors.New("notification draft changed; reload before saving")
	ErrDraftBusy    = errors.New("another notification draft save is in progress")
)

// DraftMetadata excludes receiver URLs, addresses and writing secrets.
type DraftMetadata struct {
	Revision      int64  `json:"revision"`
	AddressFamily string `json:"addressFamily"`
	Preset        string `json:"preset"`
	Signed        bool   `json:"signed"`
}

// DraftInput is request-only. It must not be logged or used as an HTTP response.
type DraftInput struct {
	Revision      int64  `json:"revision"`
	Endpoint      string `json:"endpoint"`
	PinnedIP      string `json:"pinnedIP"`
	Preset        string `json:"preset"`
	SigningSecret string `json:"signingSecret"`
}

type NotificationDrafts struct {
	root *os.Root
	stem string
	aad  []byte
}

// OpenNotificationDrafts anchors draft storage at the already private state
// directory. A key is created on the first write. Copies of
// the draft without this local key are not usable; protect both as secrets.
func OpenNotificationDrafts(statePath string) (*NotificationDrafts, error) {
	if !draftLockSupported {
		return nil, errors.New("notification drafts require local Linux file locking")
	}
	path, err := filepath.Abs(statePath)
	if err != nil {
		return nil, fmt.Errorf("resolve notification state path: %w", err)
	}
	dir := filepath.Dir(path)
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return nil, errors.New("notification state directory must not contain a symlink")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, errors.New("notification state directory must be mode 0700")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open notification state directory: %w", err)
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(info, actual) || actual.Mode().Perm() != 0700 {
		return nil, errors.Join(errors.New("notification state directory changed"), root.Close())
	}
	stem := filepath.Base(path) + ".notification-draft"
	return &NotificationDrafts{root: root, stem: stem, aad: []byte("pabu-notification-draft-v1:" + stem)}, nil
}

func (s *NotificationDrafts) Close() error { return s.root.Close() }

func (s *NotificationDrafts) Metadata() (*DraftMetadata, error) {
	record, key, err := s.load()
	defer clear(key)
	if err != nil || record == nil {
		return nil, err
	}
	meta, err := validateDraft(*record)
	if err != nil {
		return nil, err
	}
	return &meta, nil
}

func (s *NotificationDrafts) Save(input DraftInput) (DraftMetadata, error) {
	meta, err := validateDraft(input)
	if err != nil {
		return DraftMetadata{}, err
	}
	input.Preset = meta.Preset
	lock, err := lockDraftWriter(s.root, s.stem+".lock")
	if err != nil {
		return DraftMetadata{}, err
	}
	defer func() { _ = lock.Close() }() // Closing releases the process lock.
	record, key, err := s.load()
	if err != nil {
		return DraftMetadata{}, err
	}
	revision := int64(0)
	if record != nil {
		revision = record.Revision
	}
	if input.Revision != revision || revision == maxDraftRevision {
		clear(key)
		return DraftMetadata{}, ErrStaleDraft
	}
	input.Revision++
	if err := s.persist(input, key, s.stem+".bin", s.aad); err != nil {
		return DraftMetadata{}, err
	}
	meta.Revision = input.Revision
	return meta, nil
}

func (s *NotificationDrafts) persist(input DraftInput, key []byte, name string, aad []byte) error {
	if len(key) == 0 {
		key = make([]byte, draftKeySize)
		if _, err := rand.Read(key); err != nil {
			return fmt.Errorf("generate notification draft key: %w", err)
		}
		if err := s.writeAtomic(s.stem+".key", key, false); err != nil {
			clear(key)
			return err
		}
	}
	defer clear(key)
	plain, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("encode notification draft: %w", err)
	}
	defer clear(plain)
	aead, err := draftAEAD(key)
	if err != nil {
		return err
	}
	if len(plain)+aead.Overhead() > maxDraftSize {
		return ErrInvalidDraft
	}
	return s.writeAtomic(name, aead.Seal(nil, nil, plain, aad), true)
}

func validateDraft(input DraftInput) (DraftMetadata, error) {
	if input.Revision < 0 || input.Revision > maxDraftRevision || len(input.SigningSecret) < 16 || len(input.SigningSecret) > 1024 {
		return DraftMetadata{}, ErrInvalidDraft
	}
	for i := range len(input.SigningSecret) {
		if input.SigningSecret[i] < 0x21 || input.SigningSecret[i] > 0x7e {
			return DraftMetadata{}, ErrInvalidDraft
		}
	}
	review, err := ReviewReceiver(input.Endpoint, input.PinnedIP, input.Preset)
	if err != nil {
		return DraftMetadata{}, ErrInvalidDraft
	}
	return DraftMetadata{Revision: input.Revision, AddressFamily: review.PinnedIPFamily, Preset: review.Preset, Signed: true}, nil
}

func draftAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("open notification draft cipher: %w", err)
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (s *NotificationDrafts) load() (*DraftInput, []byte, error) {
	return s.loadRecord(s.stem+".bin", s.aad, false)
}

func (s *NotificationDrafts) loadRecord(name string, aad []byte, allowDisabled bool) (*DraftInput, []byte, error) {
	data, err := s.readPrivate(name, maxDraftSize)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	key, keyErr := s.readPrivate(s.stem+".key", draftKeySize)
	if errors.Is(keyErr, os.ErrNotExist) && data == nil {
		return nil, nil, nil
	}
	if keyErr != nil || len(key) != draftKeySize {
		clear(key)
		return nil, nil, errors.New("notification draft key unavailable")
	}
	if data == nil {
		return nil, key, nil
	}
	aead, err := draftAEAD(key)
	if err != nil {
		clear(key)
		return nil, nil, err
	}
	plain, err := aead.Open(nil, nil, data, aad)
	if err != nil {
		clear(key)
		return nil, nil, errors.New("notification draft authentication failed")
	}
	defer clear(plain)
	var record DraftInput
	if json.Unmarshal(plain, &record) != nil {
		clear(key)
		return nil, nil, errors.New("notification draft is not a valid record")
	}
	if allowDisabled && record == (DraftInput{}) {
		return &record, key, nil
	}
	if record.Revision <= 0 {
		clear(key)
		return nil, nil, errors.New("notification draft is not a valid record")
	}
	if _, err := validateDraft(record); err != nil {
		clear(key)
		return nil, nil, errors.New("notification draft is not a valid record")
	}
	return &record, key, nil
}

func (s *NotificationDrafts) readPrivate(name string, limit int64) ([]byte, error) {
	info, err := s.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() <= 0 || info.Size() > limit {
		return nil, errors.New("notification draft file must be private and bounded")
	}
	f, err := openDraftReader(s.root, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || actual.Mode() != info.Mode() || actual.Size() != info.Size() {
		return nil, errors.New("notification draft file changed during open")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != info.Size() {
		clear(data)
		return nil, errors.New("notification draft file changed during read")
	}
	return data, nil
}

func (s *NotificationDrafts) writeAtomic(name string, data []byte, replace bool) error {
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return fmt.Errorf("generate notification draft filename: %w", err)
	}
	temporary := s.stem + ".tmp-" + hex.EncodeToString(suffix[:])
	f, err := s.root.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("open private notification draft file: %w", err)
	}
	defer func() { _ = s.root.Remove(temporary) }()
	if _, err := f.Write(data); err != nil {
		return errors.Join(err, f.Close())
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("sync notification draft file: %w", err)
	}
	if replace {
		err = s.root.Rename(temporary, name)
	} else if err = s.root.Link(temporary, name); err == nil {
		err = s.root.Remove(temporary)
	}
	if err != nil {
		return fmt.Errorf("install notification draft file: %w", err)
	}
	return s.syncDirectory()
}

func (s *NotificationDrafts) syncDirectory() error {
	dir, err := s.root.Open(".")
	if err != nil {
		return fmt.Errorf("open notification draft directory for sync: %w", err)
	}
	return errors.Join(dir.Sync(), dir.Close())
}
