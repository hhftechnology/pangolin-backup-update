package notices

import (
	"crypto/rand"
	"errors"
	"os"
)

// The controller's private storage already enforces owner permissions, atomic
// writes and a canonical root. Keep independent keys and domains for workers.
func (s *NotificationDrafts) LoadWorkers() ([]byte, error) {
	name := s.stem + ".workers"
	data, err := s.readPrivate(name, 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	key, err := s.readPrivate(name+".key", 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	a, err := draftAEAD(key)
	if err != nil {
		return nil, err
	}
	return a.Open(nil, nil, data, []byte(name))
}

func (s *NotificationDrafts) SaveWorkers(plain []byte) error {
	name := s.stem + ".workers"
	key, err := s.readPrivate(name+".key", 32)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		rand.Read(key)
		err = s.writeAtomic(name+".key", key, false)
	}
	if err != nil {
		return err
	}
	defer clear(key)
	a, err := draftAEAD(key)
	if err != nil {
		return err
	}
	return s.writeAtomic(name, a.Seal(nil, nil, plain, []byte(name)), true)
}
