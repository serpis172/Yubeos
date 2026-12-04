package privd

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

// Samba authenticates against its own password database (tdbsam), not /etc/shadow: a Linux account can only use an
// SMB share after `smbpasswd -a`. These methods are the only place that touches that database. The password reaches
// smbpasswd on stdin (never on a command line, where ps would show it), is never logged, and only ordinary accounts
// can be given one — not root and not system users.
const (
	minSambaUID = 1000
	minSMBPass  = 8
	maxSMBPass  = 128
)

var linuxName = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// lookupSambaAccount is replaced in tests (they cannot create system accounts).
var lookupSambaAccount = lookupAccount

func registerSambaUsers(s *Server) {
	s.Register(Method{Name: "samba.setpassword", Class: Mutate, Handle: sambaSetPassword})
	s.Register(Method{Name: "samba.userstatus", Class: Read, Handle: sambaUserStatus})
}

type sambaUserInput struct {
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
}

func checkSambaUser(name string) *priv.Error {
	if !linuxName.MatchString(name) {
		return priv.Errorf(priv.CodeInvalidParams, "invalid user name")
	}
	acct, err := lookupSambaAccount(name)
	if err != nil {
		return priv.Errorf(priv.CodeInvalidParams, "no such system account")
	}
	if acct.uid < minSambaUID || acct.uid == 65534 {
		return priv.Errorf(priv.CodeInvalidParams, "SMB passwords can only be set for ordinary user accounts")
	}
	return nil
}

func checkSMBPassword(pw string) *priv.Error {
	if len(pw) < minSMBPass || len(pw) > maxSMBPass {
		return priv.Errorf(priv.CodeInvalidParams, "the password must be %d to %d characters", minSMBPass, maxSMBPass)
	}
	// smbpasswd -s reads one line per answer: a line break would split the password into two answers.
	if strings.IndexFunc(pw, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return priv.Errorf(priv.CodeInvalidParams, "the password contains a control character")
	}
	return nil
}

func sambaSetPassword(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[sambaUserInput](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkSambaUser(in.User); pe != nil {
		return nil, pe
	}
	if pe := checkSMBPassword(in.Password); pe != nil {
		return nil, pe
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// -a adds the account or, when it already has an entry, changes its password; -s reads the new password twice
	// from stdin instead of prompting.
	cmd := exec.CommandContext(cctx, "smbpasswd", "-a", "-s", in.User)
	cmd.Stdin = strings.NewReader(in.Password + "\n" + in.Password + "\n")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(out.String())
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, priv.Errorf(priv.CodeUnavailable, "smbpasswd failed: %s", msg)
	}
	return map[string]bool{"ok": true}, nil
}

func sambaUserStatus(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[sambaUserInput](raw)
	if err != nil {
		return nil, err
	}
	if !linuxName.MatchString(in.User) {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid user name")
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "pdbedit", "-L", "-u", in.User).CombinedOutput()
	if err == nil {
		return map[string]bool{"exists": true}, nil
	}
	// "Username not found!" is the normal answer for an account without an SMB entry (exit status 255). But pdbedit
	// prints the very same sentence when it cannot even open the password database (read-only /var/lib/samba,
	// missing file), so a "Failed to open" line first means the answer is unknown, not "no entry".
	text := string(out)
	if strings.Contains(text, "Username not found") && !strings.Contains(strings.ToLower(text), "failed to open") {
		return map[string]bool{"exists": false}, nil
	}
	return nil, priv.Errorf(priv.CodeUnavailable, "pdbedit failed: %s", strings.TrimSpace(string(out)))
}
