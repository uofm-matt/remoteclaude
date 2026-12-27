package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// A device token is "rcd_" and 43 base64url characters (32 random bytes). The server keeps
// only its SHA-256 in a 0600 file that it reads on every request, so a revoked token stops
// working at the next request and nothing but the file needs to be looked after.
//
//	rcgo token new NAME     prints the token once
//	rcgo token list
//	rcgo token revoke ID    ID is the id that list shows

type device struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	SHA256  string `json:"sha256,omitempty"`
	Created string `json:"created"`
	// The hash moves here when the token is revoked. It can then never come back, and a server
	// from before this change does not find it either.
	Ended string `json:"ended,omitempty"`
}

const tokenLife = 90 * 24 * time.Hour

// end is when the token stops working, and the zero time for a date that does not parse or that is
// still to come, which would give it more than its 90 days. A day is for a clock that was off.
func (d device) end() time.Time {
	made, err := time.Parse(time.RFC3339, d.Created)
	if err != nil || time.Until(made) > 24*time.Hour {
		return time.Time{}
	}
	return made.Add(tokenLife)
}

func (d *device) revoke() { d.Ended, d.SHA256 = d.SHA256+d.Ended, "" }

func hashOf(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

type deviceFile struct {
	Owner      string   `json:"owner,omitempty"`       // the Google account id of the first sign-in
	OwnerEmail string   `json:"owner_email,omitempty"` // what google.json named then
	Devices    []device `json:"devices"`
}

func (c *Config) deviceFile() string {
	return expand(env("RC_DEVICE_TOKENS_FILE", filepath.Join(filepath.Dir(c.TokenFile), "devices.json")))
}

func readDevices(path string) (deviceFile, error) {
	var f deviceFile
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	return f, json.Unmarshal(b, &f)
}

// tokenEnd is when a live device token stops working, and the zero time for any other. An
// unreadable or torn file reads as no devices, so a damaged file refuses everyone rather than
// admitting anyone.
func (s *Server) tokenEnd(tok string) (end time.Time) {
	if !strings.HasPrefix(tok, "rcd_") || len(tok) > 200 {
		return end
	}
	f, err := readDevices(s.cfg.deviceFile())
	if err != nil {
		return end
	}
	got, now := []byte(hashOf(tok)), time.Now()
	for _, d := range f.Devices { // no early exit: the time does not say which entry matched
		if subtle.ConstantTimeCompare(got, []byte(d.SHA256)) == 1 && now.Before(d.end()) {
			end = d.end()
		}
	}
	return end
}

func (s *Server) deviceFor(tok string) bool { return !s.tokenEnd(tok).IsZero() }

// updateDevices is the only way to change the file: the server and `rcgo token` both write it. No
// entry is ever dropped, because a token the file has forgotten could be paired again.
func updateDevices(path string, change func(*deviceFile) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	unlock, err := lockFile(path)
	if err != nil {
		return err
	}
	defer unlock()
	f, err := readDevices(path)
	if err != nil {
		return err
	}
	if err := change(&f); err != nil {
		return err
	}
	return saveDevices(path, f)
}

// lockFile waits until no other program holds the lock on path. The lock is a file of its own,
// because saving replaces the file itself.
func lockFile(path string) (unlock func(), err error) {
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	return func() { _ = lock.Close() }, nil // which lets go of the lock
}

func randomB64(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func saveDevices(path string, f deviceFile) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, ".devices-", b)
}

var errNoSuchID = errors.New("no such id")

// tokenCommand runs `rcgo token ...` and returns the exit code.
func tokenCommand(cfg *Config, args []string) int {
	path := cfg.deviceFile()
	var err error
	switch {
	case len(args) == 2 && args[0] == "new" && args[1] != "":
		tok, d := "rcd_"+randomB64(32), device{ID: randomB64(6), Name: args[1], Created: time.Now().UTC().Format(time.RFC3339)}
		d.SHA256 = hashOf(tok)
		if err = updateDevices(path, func(f *deviceFile) error { f.Devices = append(f.Devices, d); return nil }); err == nil {
			fmt.Println(tok)
			fmt.Fprintln(os.Stderr, "id:", d.ID, "(shown once; only its hash is kept)")
		}
	case len(args) == 1 && args[0] == "list":
		var f deviceFile
		f, err = readDevices(path)
		for _, d := range f.Devices {
			state := "ends " + d.end().Format(time.RFC3339)
			if d.Ended != "" {
				state = "revoked"
			}
			fmt.Printf("%s  %s  %s  %q\n", d.ID, d.Created, state, d.Name)
		}
	case len(args) == 2 && args[0] == "revoke":
		err = updateDevices(path, func(f *deviceFile) error {
			i := slices.IndexFunc(f.Devices, func(d device) bool { return d.ID == args[1] })
			if i < 0 {
				return errNoSuchID
			}
			f.Devices[i].revoke()
			return nil
		})
	default:
		fmt.Fprintln(os.Stderr, "usage: rcgo token new NAME | list | revoke ID")
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
