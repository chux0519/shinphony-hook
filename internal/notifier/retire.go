package notifier

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// RetiredDir is where a dead pairing's credential goes (F1b,
// iter-20261119-1830-trace-findings): out of delivery, but kept so the move
// can be undone by hand.
const RetiredDir = "retired"

// Pairing is one paired phone as `pairings` lists it: never the host token.
type Pairing struct {
	Profile string
	Host    string
	Lane    string
	E2E     bool
	// Created is the credential's mtime (updates keep it).
	Created time.Time
	// Phone is the stored phone tag ("" untagged). Never printed: only
	// compared with the asking phone's.
	Phone string
}

// Pairings lists the active pairings (the files delivery reads).
func (m Manager) Pairings() ([]Pairing, error) {
	profiles, err := m.Profiles()
	if err != nil {
		return nil, err
	}
	out := make([]Pairing, 0, len(profiles))
	for _, p := range profiles {
		c, err := (store{m.Directory}).load(p)
		if err != nil {
			continue
		}
		var created time.Time
		if path, e := (store{m.Directory}).path(p); e == nil {
			if info, e := os.Stat(path); e == nil {
				created = info.ModTime()
			}
		}
		out = append(out, Pairing{Profile: p, Host: c.Host, Lane: c.Lane, E2E: c.E2E != nil, Created: created, Phone: c.Phone})
	}
	return out, nil
}

var errNotPaired = errors.New("not_paired")

// Retire moves one pairing's credential to retired/ (0700). An earlier retired
// copy of the same profile is kept under a dated name.
func (m Manager) Retire(profile string) error {
	s := store{m.Directory}
	if err := checkPrivate(s.dir, true); err != nil {
		return err
	}
	from, err := s.path(profile)
	if err != nil {
		return err
	}
	unlock, err := s.lock(profile)
	if err != nil {
		return err
	}
	defer unlock()
	if err = checkPrivate(from, false); err != nil {
		if os.IsNotExist(err) {
			return errNotPaired
		}
		return err
	}
	dir := filepath.Join(s.dir, RetiredDir)
	if err = makePrivateDir(dir); err != nil && !os.IsExist(err) {
		return errUnsafe
	}
	if err = checkPrivate(dir, true); err != nil {
		return err
	}
	to := filepath.Join(dir, profile+".json")
	if _, err = os.Lstat(to); err == nil {
		to = filepath.Join(dir, profile+"-"+strconv.FormatInt(time.Now().Unix(), 10)+".json")
	}
	return os.Rename(from, to)
}

// RetireHost retires every pairing of one hostId and returns their profiles.
func (m Manager) RetireHost(host string) ([]string, error) {
	pairings, err := m.Pairings()
	if err != nil {
		return nil, err
	}
	var done []string
	for _, p := range pairings {
		if p.Host != host {
			continue
		}
		if err = m.Retire(p.Profile); err != nil {
			return done, err
		}
		done = append(done, p.Profile)
	}
	if len(done) == 0 {
		return nil, errNotPaired
	}
	return done, nil
}

// IsNotPaired reports a Retire of a pairing that does not exist.
func IsNotPaired(err error) bool { return errors.Is(err, errNotPaired) }
