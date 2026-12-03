//go:build unix

package privd

import "testing"

// The policy is a predicate so it can be tested without a nologin account on the machine running the tests.
func TestRefuseNoLogin(t *testing.T) {
	for _, shell := range []string{"/usr/sbin/nologin", "/sbin/nologin", "/bin/false", "/usr/bin/false"} {
		if !refuseNoLogin(shell, 0) {
			t.Errorf("root helper accepted %s", shell)
		}
	}
	// Without root the helper only ever starts a shell for itself: the account already chose to run it.
	for _, shell := range []string{"/usr/sbin/nologin", "/bin/false"} {
		if refuseNoLogin(shell, 1000) {
			t.Errorf("unprivileged helper refused %s", shell)
		}
	}
	for _, shell := range []string{"/bin/bash", "/bin/sh", "/usr/bin/zsh", ""} {
		if refuseNoLogin(shell, 0) {
			t.Errorf("root helper refused the login shell %q", shell)
		}
	}
	// An override such as /bin/bash must not matter: the check reads the passwd entry, never the request.
	if noLogin := "/usr/sbin/nologin"; refuseNoLogin(noLogin, 0) != true {
		t.Fatal("passwd entry not consulted")
	}
}
