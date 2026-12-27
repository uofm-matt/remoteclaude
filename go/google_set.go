package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"strings"
)

const googleUsage = `usage: rcgo google set --web ID --android ID --email you@gmail.com --home RANGE [--not-home ADDRESS] [--desktop FILE]
  --web, --android  the two client ids of one Google project
  --email           the account whose first sign-in is taken as the owner
  --home            where a phone may sign in, as in 192.168.0.0/24; more with commas
  --not-home        addresses in there that are not home, the router first; more with commas
  --desktop         for ` + "`rcgo login`" + ` on this computer: what Google lets you download for a client of
                    the type Desktop app, as client_secret_….json. Without it the client from before
                    stays, if --web is still the same`

// googleCommand runs `rcgo google set ...` and returns the exit code. The server reads the file
// at each request, so nothing has to be restarted.
func googleCommand(cfg *Config, args []string) int {
	if len(args) == 0 || args[0] != "set" {
		fmt.Fprintln(os.Stderr, googleUsage)
		return 2
	}
	was, _ := (&Server{cfg: cfg}).google()
	g, err := parseGoogle(args[1:], was)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n%s\n", err, googleUsage)
		return 2
	}
	b, err := json.MarshalIndent(g, "", "  ")
	if err == nil {
		err = writeAtomic(cfg.googleFile(), ".google-", append(b, '\n'))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("wrote", cfg.googleFile())
	fmt.Println("Phones that are signed in stay so. `rcgo token list` shows them, `rcgo token revoke ID` ends one.")
	if len(g.NotHome) == 0 {
		fmt.Println("No --not-home: if the router stands in for remote devices, they count as home.")
	}
	if g.Desktop == "" {
		fmt.Println("No --desktop: `rcgo login` cannot sign this computer in.")
	}
	return 0
}

func parseGoogle(args []string, was googleFile) (g googleFile, err error) {
	var home, notHome, desktop string
	fs := flag.NewFlagSet("google set", flag.ContinueOnError)
	fs.SetOutput(new(strings.Builder)) // the caller prints the error with the usage
	fs.StringVar(&g.Web, "web", "", "")
	fs.StringVar(&g.Android, "android", "", "")
	fs.StringVar(&g.Email, "email", "", "")
	fs.StringVar(&home, "home", "", "")
	fs.StringVar(&notHome, "not-home", "", "")
	fs.StringVar(&desktop, "desktop", "", "")
	if err := fs.Parse(args); err != nil {
		return g, err
	}
	if fs.NArg() > 0 {
		return g, fmt.Errorf("not understood: %q", fs.Arg(0))
	}
	for name, id := range map[string]string{"web": g.Web, "android": g.Android} {
		if !clientID(id) {
			return g, fmt.Errorf("--%s is not a Google client id", name) // not shown: it may be the secret
		}
	}
	for part := range strings.SplitSeq(home, ",") {
		p, err := netip.ParsePrefix(part)
		if err != nil {
			return g, fmt.Errorf("--home needs a range, not %q", part)
		}
		g.Home = append(g.Home, p.Masked())
	}
	for _, part := range strings.FieldsFunc(notHome, func(c rune) bool { return c == ',' }) {
		a, err := netip.ParseAddr(part)
		if err != nil {
			return g, fmt.Errorf("--not-home needs addresses, not %q", part)
		}
		g.NotHome = append(g.NotHome, a)
	}
	if desktop != "" {
		b, err := os.ReadFile(desktop)
		if err != nil {
			return g, err
		}
		var f struct {
			Installed struct {
				ID     string `json:"client_id"`
				Secret string `json:"client_secret"`
			}
		}
		if err := json.Unmarshal(b, &f); err != nil || !clientID(f.Installed.ID) || f.Installed.Secret == "" {
			return g, errors.New("--desktop is not Google's file for a Desktop app client")
		}
		g.Desktop, g.DesktopSecret = f.Installed.ID, f.Installed.Secret
	} else if was.Web == g.Web { // Google shows the secret once, so a new home range must not lose it
		g.Desktop, g.DesktopSecret = was.Desktop, was.DesktopSecret
	}
	return g, g.check()
}

func clientID(id string) bool {
	n, ok := strings.CutSuffix(id, ".apps.googleusercontent.com")
	return ok && n != ""
}
