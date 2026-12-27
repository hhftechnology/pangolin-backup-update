package notices

import (
	"context"
	"errors"
	"os"
)

// The active record has its own authenticated domain. An encrypted zero
// record disables delivery even if environment credentials remain mounted.
func (s *NotificationDrafts) activeAAD() []byte {
	return []byte("pabu-notification-active-v1:" + s.stem)
}

func (d DraftInput) options() Options {
	return Options{Endpoint: d.Endpoint, Address: d.PinnedIP, Secret: d.SigningSecret, Preset: d.Preset}
}

// Restore enrolls the last explicitly selected receiver at controller startup.
func (s *NotificationDrafts) Restore(ctx context.Context, store Store, fallback Options) (*Webhook, int64, error) {
	opts, revision, err := s.EffectiveReceiver(fallback)
	if err != nil {
		return nil, 0, err
	}
	hook, err := ConfigureWithOptions(ctx, opts, store)
	return hook, revision, err
}

// EffectiveReceiver returns the receiver Restore would enroll: the saved
// selection (an explicit disable included) replaces the environment
// fallback. It writes nothing, so the config check can validate the same
// receiver that startup will use.
func (s *NotificationDrafts) EffectiveReceiver(fallback Options) (Options, int64, error) {
	active, key, err := s.loadRecord(s.stem+".active", s.activeAAD(), true)
	defer clear(key)
	if err != nil {
		return Options{}, 0, err
	}
	if active == nil {
		return fallback, 0, nil
	}
	return active.options(), active.Revision, nil
}

func (s *NotificationDrafts) Activate(ctx context.Context, store Store, draftRevision int64) (*Webhook, error) {
	if draftRevision <= 0 {
		return nil, ErrInvalidDraft
	}
	return s.selectReceiver(ctx, store, draftRevision)
}

func (s *NotificationDrafts) Disable(ctx context.Context, store Store) error {
	_, err := s.selectReceiver(ctx, store, 0)
	return err
}

func (s *NotificationDrafts) selectReceiver(ctx context.Context, store Store, revision int64) (*Webhook, error) {
	lock, err := lockDraftWriter(s.root, s.stem+".lock")
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Close() }()
	name := s.stem + ".active"
	previous, err := s.readPrivate(name, maxDraftSize)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var selected DraftInput
	var key []byte
	if revision != 0 {
		var draft *DraftInput
		draft, key, err = s.load()
		if err != nil {
			return nil, err
		}
		if draft == nil || draft.Revision != revision {
			clear(key)
			return nil, ErrStaleDraft
		}
		selected = *draft
	} else {
		_, key, err = s.loadRecord(name, s.activeAAD(), true)
		if err != nil {
			return nil, err
		}
	}
	// Persist first so restart can reconcile an interrupted enrollment.
	if err := s.persist(selected, key, name, s.activeAAD()); err != nil {
		return nil, err
	}
	hook, err := ConfigureWithOptions(ctx, selected.options(), store)
	if err != nil {
		var rollback error
		if previous == nil {
			rollback = s.root.Remove(name)
			if rollback == nil {
				rollback = s.syncDirectory()
			}
		} else {
			rollback = s.writeAtomic(name, previous, true)
		}
		return nil, errors.Join(err, rollback)
	}
	return hook, nil
}

// ActiveRevision returns configured=true and revision zero for an explicit disable.
func (s *NotificationDrafts) ActiveRevision() (revision int64, configured bool, err error) {
	active, key, err := s.loadRecord(s.stem+".active", s.activeAAD(), true)
	defer clear(key)
	if err != nil || active == nil {
		return 0, false, err
	}
	return active.Revision, true, nil
}
