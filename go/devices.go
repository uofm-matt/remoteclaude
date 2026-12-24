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
	"strings"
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
	SHA256  string `json:"sha256"`
	Created string `json:"created"`
}

type deviceFile struct {
	Devices []device `json:"devices"`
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

// deviceFor is true when tok is a live device token. An unreadable or torn file reads as no
// devices, so a damaged file refuses everyone rather than admitting anyone.
func (s *Server) deviceFor(tok string) bool {
	if !strings.HasPrefix(tok, "rcd_") || len(tok) > 200 {
		return false
	}
	f, err := readDevices(s.cfg.deviceFile())
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(tok))
	got := []byte(hex.EncodeToString(sum[:]))
	ok := 0
	for _, d := range f.Devices { // no early exit: the time does not say which entry matched
		ok |= subtle.ConstantTimeCompare(got, []byte(d.SHA256))
	}
	return ok == 1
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

// tokenCommand runs `rcgo token ...` and returns the exit code.
func tokenCommand(cfg *Config, args []string) int {
	path := cfg.deviceFile()
	f, err := readDevices(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot read", path+":", err)
		return 1
	}
	switch {
	case len(args) == 2 && args[0] == "new" && args[1] != "":
		tok := "rcd_" + randomB64(32)
		sum := sha256.Sum256([]byte(tok))
		f.Devices = append(f.Devices, device{
			ID: randomB64(6), Name: args[1], SHA256: hex.EncodeToString(sum[:]),
			Created: time.Now().UTC().Format(time.RFC3339),
		})
		if err := saveDevices(path, f); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println(tok)
		fmt.Fprintln(os.Stderr, "id:", f.Devices[len(f.Devices)-1].ID, "(shown once; only its hash is kept)")
	case len(args) == 1 && args[0] == "list":
		for _, d := range f.Devices {
			fmt.Printf("%s  %s  %s\n", d.ID, d.Created, d.Name)
		}
	case len(args) == 2 && args[0] == "revoke":
		kept := f.Devices[:0]
		for _, d := range f.Devices {
			if d.ID != args[1] {
				kept = append(kept, d)
			}
		}
		if len(kept) == len(f.Devices) {
			fmt.Fprintln(os.Stderr, "no such id")
			return 1
		}
		f.Devices = kept
		if err := saveDevices(path, f); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: rcgo token new NAME | list | revoke ID")
		return 2
	}
	return 0
}
