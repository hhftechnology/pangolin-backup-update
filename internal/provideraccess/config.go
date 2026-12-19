// Package provideraccess scopes read-only DNS provider credentials to
// runtime-enrolled zones. Browser input never selects secret names or paths.
package provideraccess

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const maxSecretBytes = 512
const maxBindings = 32

var (
	zoneID         = regexp.MustCompile(`^[0-9a-f]{32}$`)
	ref            = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	label          = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	ErrInvalid     = errors.New("invalid DNS read enrollment configuration")
	ErrUnavailable = errors.New("enrolled DNS credential unavailable")
)

type enrollment struct {
	Provider string `json:"provider"`
	Zone     string `json:"zone"`
	ZoneID   string `json:"zoneId"`
	Token    string `json:"tokenRef"`
	Key      string `json:"apiKeyRef"`
	Secret   string `json:"secretKeyRef"`
}

// Bindings holds only trusted secret references.
type Bindings struct {
	dir     string
	entries []enrollment
}

type Credentials struct {
	Zone             string
	CloudflareToken  string `json:"-"`
	PorkbunAPIKey    string `json:"-"`
	PorkbunSecretKey string `json:"-"`
}

func Parse(raw, secretDir string) (*Bindings, error) {
	if raw == "" {
		return &Bindings{}, nil
	}
	if len(raw) > 16<<10 || !filepath.IsAbs(secretDir) || filepath.Clean(secretDir) != secretDir || secretDir == "/" {
		return nil, ErrInvalid
	}
	var entries []enrollment
	if err := jsonv2.Unmarshal([]byte(raw), &entries, jsonv2.RejectUnknownMembers(true)); err != nil || entries == nil || len(entries) > maxBindings {
		return nil, ErrInvalid
	}
	seen := make(map[[2]string]struct{}, len(entries))
	zones := make(map[string]struct{})
	for _, entry := range entries {
		if !validName(entry.Zone) {
			return nil, ErrInvalid
		}
		switch entry.Provider {
		case "cloudflare":
			if !zoneID.MatchString(entry.ZoneID) || !ref.MatchString(entry.Token) || entry.Key != "" || entry.Secret != "" {
				return nil, ErrInvalid
			}
			if _, ok := zones[entry.ZoneID]; ok {
				return nil, ErrInvalid
			}
			zones[entry.ZoneID] = struct{}{}
		case "porkbun":
			if entry.ZoneID != "" || entry.Token != "" || !ref.MatchString(entry.Key) || !ref.MatchString(entry.Secret) || entry.Key == entry.Secret {
				return nil, ErrInvalid
			}
		default:
			return nil, ErrInvalid
		}
		key := [2]string{entry.Provider, entry.Zone}
		if _, ok := seen[key]; ok {
			return nil, ErrInvalid
		}
		seen[key] = struct{}{}
	}
	return &Bindings{dir: secretDir, entries: entries}, nil
}

func validName(name string) bool {
	if len(name) > 253 {
		return false
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return false
	}
	for _, part := range labels {
		if !label.MatchString(part) {
			return false
		}
	}
	return true
}

func (b *Bindings) match(provider, name, zone string) (enrollment, bool) {
	base := name
	if provider == "cloudflare" && len(name) <= 253 {
		base = strings.TrimPrefix(name, "*.")
	}
	if b == nil || !validName(base) {
		return enrollment{}, false
	}
	var selected enrollment
	for _, entry := range b.entries {
		if entry.Provider != provider || entry.ZoneID != zone || (name != entry.Zone && !strings.HasSuffix(name, "."+entry.Zone)) {
			continue
		}
		// An explicitly enrolled child zone outranks its parent for Porkbun.
		if len(entry.Zone) > len(selected.Zone) {
			selected = entry
		}
	}
	return selected, selected.Zone != ""
}

func (b *Bindings) Configured(provider, name, zone string) bool {
	_, ok := b.match(provider, name, zone)
	return ok
}

func (b *Bindings) Resolve(provider, name, zone string) (value Credentials, result error) {
	e, ok := b.match(provider, name, zone)
	if !ok {
		return Credentials{}, ErrUnavailable
	}
	root, err := os.OpenRoot(b.dir)
	if err != nil {
		return Credentials{}, ErrUnavailable
	}
	defer func() {
		if root.Close() != nil {
			value, result = Credentials{}, ErrUnavailable
		}
	}()
	switch e.Provider {
	case "cloudflare":
		token, err := readSecret(root, e.Token)
		if err != nil {
			return Credentials{}, err
		}
		return Credentials{Zone: e.Zone, CloudflareToken: token}, nil
	case "porkbun":
		key, err := readSecret(root, e.Key)
		if err != nil {
			return Credentials{}, err
		}
		secret, err := readSecret(root, e.Secret)
		if err != nil {
			return Credentials{}, err
		}
		return Credentials{Zone: e.Zone, PorkbunAPIKey: key, PorkbunSecretKey: secret}, nil
	}
	return Credentials{}, ErrUnavailable
}

func readSecret(root *os.Root, name string) (string, error) {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSecretBytes {
		return "", ErrUnavailable
	}
	file, err := root.Open(name)
	if err != nil {
		return "", ErrUnavailable
	}
	opened, statErr := file.Stat()
	if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) || opened.Size() > maxSecretBytes {
		if closeErr := file.Close(); closeErr != nil {
			return "", ErrUnavailable
		}
		return "", ErrUnavailable
	}
	bytes, readErr := io.ReadAll(io.LimitReader(file, maxSecretBytes+1))
	if errors.Join(readErr, file.Close()) != nil || len(bytes) > maxSecretBytes {
		return "", ErrUnavailable
	}
	value := strings.TrimRight(string(bytes), "\r\n")
	if value == "" || strings.ContainsFunc(value, func(ch rune) bool { return ch <= 0x20 || ch >= 0x7f }) {
		return "", ErrUnavailable
	}
	return value, nil
}
