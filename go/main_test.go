package main

import (
	"bufio"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The test binary is the real program when RC_TEST_MAIN is set, so main itself can be run.
func TestMain(m *testing.M) {
	if os.Getenv("RC_TEST_MAIN") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// program is `rcgo args...` in a home of its own, on ports the system picks.
func program(t *testing.T, home, tlsPort string, args ...string) *exec.Cmd {
	t.Helper()
	token := filepath.Join(home, "token")
	if err := os.WriteFile(token, []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = []string{
		"RC_TEST_MAIN=1", "HOME=" + home, "PATH=" + os.Getenv("PATH"), "RC_LAUNCHER_BIND=127.0.0.1", "RC_LAUNCHER_PORT=0",
		"RC_TLS_PORT=" + tlsPort, "RC_LAUNCHER_TOKEN_FILE=" + token, "RC_TLS_DIR=" + filepath.Join(home, "tls"),
		"RC_PROJECTS_PARENT=" + home, "RC_SHARE_DIR=" + home, "RC_STATE_DIR=" + home,
	}
	return cmd
}

// start runs the server until it says it is on plain HTTP, the last port it opens, or gives up.
func start(t *testing.T, home, tlsPort string) (output string, up bool) {
	t.Helper()
	cmd := program(t, home, tlsPort)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	stuck := time.AfterFunc(10*time.Second, func() { _ = cmd.Process.Kill() })
	defer stuck.Stop()
	for lines := bufio.NewScanner(out); lines.Scan(); {
		output += lines.Text() + "\n"
		if strings.Contains(lines.Text(), "http://") {
			return output, true
		}
	}
	return output, false
}

func TestStartupWithAndWithoutAUsableCertificate(t *testing.T) {
	home := t.TempDir()
	if out, up := start(t, home, "0"); !up || !strings.Contains(out, "no HTTPS") {
		t.Error("without a certificate it runs on plain HTTP and says so:", up, out)
	}
	out, err := program(t, home, "0", "cert", "10.0.0.5").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ca.pem") {
		t.Fatal(err, string(out))
	}
	if out, up := start(t, home, "0"); !up || !strings.Contains(out, "https://") {
		t.Error("with one it opens both ports:", up, out)
	}
	if out, err := program(t, home, "0", "cert", "https://10.0.0.5").CombinedOutput(); err == nil {
		t.Error("a URL was accepted as a host:", string(out))
	}

	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	_, port, _ := net.SplitHostPort(taken.Addr().String())
	if out, up := start(t, home, port); up {
		t.Error("it ran on without HTTPS when the port was taken:", out)
	}
	if err := os.WriteFile(filepath.Join(home, "tls", "server.pem"), []byte("torn"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, up := start(t, home, "0"); up {
		t.Error("it ran on without HTTPS when the certificate was torn:", out)
	}
}
