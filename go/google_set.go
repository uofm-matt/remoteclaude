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

const googleUsage = `usage: rcgo google set --web ID --android ID --email you@gmail.com --home RANGE [--not-home ADDRESS]
  --web, --android  the two client ids of one Google project
  --email           the account whose first sign-in is taken as the owner
  --home            where a phone may sign in, as in 192.0.2.0/24; more with commas
  --not-home        addresses in there that are not home, the router first; more with commas`

// googleCommand runs `rcgo google set ...` and returns the exit code. The server reads the file
// at each request, so nothing has to be restarted.
func googleCommand(cfg *Config, args []string) int {
	if len(args) == 0 || args[0] != "set" {
		fmt.Fprintln(os.Stderr, googleUsage)
		return 2
	}
	g, err := parseGoogle(args[1:])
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
	if len(g.NotHome) == 0 {
		fmt.Println("No --not-home: if the router stands in for remote devices, they count as home.")
	}
	return 0
}

func parseGoogle(args []string) (g googleFile, err error) {
	var home, notHome string
	fs := flag.NewFlagSet("google set", flag.ContinueOnError)
	fs.SetOutput(new(strings.Builder)) // the caller prints the error with the usage
	fs.StringVar(&g.Web, "web", "", "")
	fs.StringVar(&g.Android, "android", "", "")
	fs.StringVar(&g.Email, "email", "", "")
	fs.StringVar(&home, "home", "", "")
	fs.StringVar(&notHome, "not-home", "", "")
	if err := fs.Parse(args); err != nil {
		return g, err
	}
	if fs.NArg() > 0 {
		return g, fmt.Errorf("not understood: %q", fs.Arg(0))
	}
	for name, id := range map[string]string{"web": g.Web, "android": g.Android} {
		if n, ok := strings.CutSuffix(id, ".apps.googleusercontent.com"); !ok || n == "" {
			return g, fmt.Errorf("--%s is not a Google client id", name) // not shown: it may be the secret
		}
	}
	if g.Web == g.Android {
		return g, errors.New("--web and --android are the same client")
	}
	if !googleVouchesFor(g.Email) {
		return g, fmt.Errorf("not a gmail.com address: %q", g.Email)
	}
	for part := range strings.SplitSeq(home, ",") {
		p, err := netip.ParsePrefix(part)
		if err != nil || !p.Addr().Is4() || !p.Addr().IsPrivate() || p.Bits() < 16 {
			return g, fmt.Errorf("--home needs private IPv4 ranges of /16 or smaller, not %q", part)
		}
		g.Home = append(g.Home, p.Masked())
	}
	if notHome == "" {
		return g, nil
	}
	for part := range strings.SplitSeq(notHome, ",") {
		a, err := netip.ParseAddr(part)
		if err != nil || !a.Is4() {
			return g, fmt.Errorf("--not-home needs IPv4 addresses, not %q", part)
		}
		g.NotHome = append(g.NotHome, a)
	}
	return g, nil
}
