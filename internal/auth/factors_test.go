package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/identity"
	"github.com/serpis172/Yubeos/internal/netx"
	"github.com/serpis172/Yubeos/internal/totp"
	"github.com/serpis172/Yubeos/internal/webauthn"
	"github.com/serpis172/Yubeos/internal/webauthn/webauthntest"
)

// waClient is a local browser client with a relying party, for the second-factor and passkey tests.
var waClient = Client{IP: "192.168.1.20", Origin: netx.Local, UserAgent: "Mozilla/5.0 (X11; Linux x86_64) Firefox/130.0", RPID: "nas.lan", RPOrigin: "https://nas.lan"}

// totpCode returns a code for a fresh time step (each step is accepted once).
func totpCode(e *env, secret []byte) string {
	e.clk.Advance(31 * time.Second)
	return totp.Code(secret, totp.Step(e.clk.Now()))
}

func waChallenge(t *testing.T, ch *Challenge) []byte {
	t.Helper()
	if ch.WebAuthn == nil {
		t.Fatal("no webauthn options in the challenge")
	}
	s, ok := ch.WebAuthn["challenge"].(string)
	if !ok || s == "" {
		t.Fatalf("no challenge in the webauthn options: %+v", ch.WebAuthn)
	}
	b, err := webauthn.FromB64(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func assertion(au *webauthntest.Authenticator, chal []byte) *Assertion {
	ad, cd, sig := au.Assert(chal)
	return &Assertion{RawID: au.ID, AuthenticatorData: ad, ClientDataJSON: cd, Signature: sig}
}

// signInWithTOTP enrols bob's password and TOTP under the "all" policy and signs in with the code.
func signInWithTOTP(t *testing.T, e *env, user string) (token string, a *Authenticated, secret []byte, recovery []string) {
	t.Helper()
	ctx := context.Background()
	e.enrol(t, user, pw)
	r, err := e.svc.Login(ctx, user, pw, waClient)
	if err != nil || !r.Session.EnrollmentRequired {
		t.Fatalf("enrolment-only login: %v %+v", err, r)
	}
	enr := &Authenticated{Session: r.Session, Role: r.Role}
	s, _, err := e.svc.TOTPBegin(ctx, enr, waClient)
	if err != nil {
		t.Fatal(err)
	}
	secret, err = totp.DecodeSecret(s)
	if err != nil {
		t.Fatal(err)
	}
	recovery, err = e.svc.TOTPConfirm(ctx, enr, totpCode(e, secret), waClient)
	if err != nil || len(recovery) != 10 {
		t.Fatalf("totp confirm: %v, %d codes", err, len(recovery))
	}
	lr, err := e.svc.Login(ctx, user, pw, waClient)
	if err != nil || lr.Challenge == nil {
		t.Fatalf("login must ask for the second factor: %v %+v", err, lr)
	}
	res, err := e.svc.CompleteLogin(ctx, lr.Challenge.ID, SecondFactor{Method: "totp", Code: totpCode(e, secret)}, false, waClient)
	if err != nil {
		t.Fatal(err)
	}
	a, err = e.svc.Authenticate(ctx, res.Token)
	if err != nil {
		t.Fatal(err)
	}
	return res.Token, a, secret, recovery
}

func TestTOTPEnrolmentAndLogin(t *testing.T) {
	e := newEnvCfg(t, Config{Require2FA: "all", TrustedDeviceDays: 30}, idents())
	ctx := context.Background()
	e.enrol(t, "bob", pw)
	r, err := e.svc.Login(ctx, "bob", pw, waClient)
	if err != nil || !r.Session.EnrollmentRequired || r.Token == "" {
		t.Fatalf("enrolment-only session expected: %v %+v", err, r)
	}
	a := &Authenticated{Session: r.Session, Role: r.Role}

	sec, uri, err := e.svc.TOTPBegin(ctx, a, waClient)
	if err != nil || sec == "" || !strings.HasPrefix(uri, "otpauth://totp/Yubeos:bob?") {
		t.Fatalf("totp begin: %q %q %v", sec, uri, err)
	}
	secret, err := totp.DecodeSecret(sec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.TOTPConfirm(ctx, a, "000000", waClient); !errors.Is(err, ErrInvalidSecondFactor) {
		t.Fatalf("wrong code must be refused: %v", err)
	}
	codes, err := e.svc.TOTPConfirm(ctx, a, totpCode(e, secret), waClient)
	if err != nil || len(codes) != 10 {
		t.Fatalf("confirm: %v, %d recovery codes", err, len(codes))
	}
	if _, _, err := e.svc.TOTPBegin(ctx, a, waClient); !errors.Is(err, ErrAlreadyEnrolled) {
		t.Fatalf("second TOTP enrolment must be refused: %v", err)
	}
	fi, err := e.svc.Factors(ctx, a)
	if err != nil || !fi.TOTP || fi.RecoveryLeft != 10 || !fi.Required || len(fi.Passkeys) != 0 {
		t.Fatalf("factors: %+v %v", fi, err)
	}
	// the enrolment session is no longer restricted
	if got, err := e.svc.Authenticate(ctx, r.Token); err != nil || got.Session.EnrollmentRequired {
		t.Fatalf("enrolment must be cleared: %v %+v", err, got)
	}

	// password login now returns a challenge, not a session
	lr, err := e.svc.Login(ctx, "bob", pw, waClient)
	if err != nil || lr.Token != "" || lr.Challenge == nil || lr.Challenge.ID == "" || lr.Challenge.ExpiresAt.IsZero() {
		t.Fatalf("challenge expected: %v %+v", err, lr)
	}
	ch := lr.Challenge
	if len(ch.Methods) != 2 || ch.Methods[0] != "totp" || ch.Methods[1] != "recovery" {
		t.Fatalf("methods: %v", ch.Methods)
	}
	if _, err := e.svc.CompleteLogin(ctx, "no-such-challenge", SecondFactor{Method: "totp", Code: "000000"}, false, waClient); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("unknown challenge: %v", err)
	}
	if _, err := e.svc.CompleteLogin(ctx, ch.ID, SecondFactor{Method: "totp", Code: "000000"}, false, waClient); !errors.Is(err, ErrInvalidSecondFactor) {
		t.Fatalf("wrong code: %v", err)
	}
	if _, err := e.svc.CompleteLogin(ctx, ch.ID, SecondFactor{Method: "bogus"}, false, waClient); !errors.Is(err, ErrInvalidSecondFactor) {
		t.Fatalf("unknown method: %v", err)
	}
	res, err := e.svc.CompleteLogin(ctx, ch.ID, SecondFactor{Method: "totp", Code: totpCode(e, secret)}, true, waClient)
	if err != nil || res.Token == "" || res.DeviceToken == "" {
		t.Fatalf("complete login with trust: %v %+v", err, res)
	}
	got, err := e.svc.Authenticate(ctx, res.Token)
	if err != nil || strings.Join(got.Session.Factors, "+") != "password+totp" {
		t.Fatalf("session factors: %v %+v", err, got)
	}
	// the same challenge cannot be used twice
	if _, err := e.svc.CompleteLogin(ctx, ch.ID, SecondFactor{Method: "totp", Code: totpCode(e, secret)}, false, waClient); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("used challenge: %v", err)
	}
}

func TestChallengesAreBoundToTheClientAndExpire(t *testing.T) {
	e := newEnvCfg(t, Config{Require2FA: "all"}, idents())
	ctx := context.Background()
	_, _, secret, _ := signInWithTOTP(t, e, "bob")
	open := func() string {
		t.Helper()
		lr, err := e.svc.Login(ctx, "bob", pw, waClient)
		if err != nil || lr.Challenge == nil {
			t.Fatalf("login: %v %+v", err, lr)
		}
		return lr.Challenge.ID
	}
	sf := SecondFactor{Method: "totp", Code: "000000"}

	// another address: the challenge is killed
	id := open()
	other := waClient
	other.IP = "192.168.1.99"
	if _, err := e.svc.CompleteLogin(ctx, id, sf, false, other); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("other IP: %v", err)
	}
	if _, err := e.svc.CompleteLogin(ctx, id, sf, false, waClient); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("challenge must be dead after a bound-client mismatch: %v", err)
	}

	// another browser family
	id = open()
	other = waClient
	other.UserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120"
	if _, err := e.svc.CompleteLogin(ctx, id, sf, false, other); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("other browser: %v", err)
	}

	// five wrong attempts are allowed, the sixth kills the challenge
	id = open()
	for i := 0; i < challengeTries; i++ {
		if _, err := e.svc.CompleteLogin(ctx, id, sf, false, waClient); !errors.Is(err, ErrInvalidSecondFactor) {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	if _, err := e.svc.CompleteLogin(ctx, id, sf, false, waClient); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("too many attempts must kill the challenge: %v", err)
	}

	// expired
	id = open()
	e.clk.Advance(challengeTTL + time.Second)
	if _, err := e.svc.CompleteLogin(ctx, id, SecondFactor{Method: "totp", Code: totpCode(e, secret)}, false, waClient); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("expired challenge: %v", err)
	}
	if _, err := e.svc.CompleteLogin(ctx, "", sf, false, waClient); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("empty id: %v", err)
	}
}

func TestRecoveryCodeLoginRevokesDevices(t *testing.T) {
	e := newEnvCfg(t, Config{Require2FA: "all", TrustedDeviceDays: 30}, idents())
	ctx := context.Background()
	_, _, secret, codes := signInWithTOTP(t, e, "bob")

	lr, _ := e.svc.Login(ctx, "bob", pw, waClient)
	res, err := e.svc.CompleteLogin(ctx, lr.Challenge.ID, SecondFactor{Method: "totp", Code: totpCode(e, secret)}, true, waClient)
	if err != nil || res.DeviceToken == "" {
		t.Fatalf("trusted login: %v %+v", err, res)
	}
	if d, _ := e.svc.ListDevices(ctx, "bob", ""); len(d) != 1 {
		t.Fatalf("want one trusted device, got %d", len(d))
	}
	lr, _ = e.svc.Login(ctx, "bob", pw, waClient)
	res, err = e.svc.CompleteLogin(ctx, lr.Challenge.ID, SecondFactor{Method: "recovery", Code: codes[0]}, false, waClient)
	if err != nil || res.Token == "" {
		t.Fatalf("recovery login: %v", err)
	}
	got, err := e.svc.Authenticate(ctx, res.Token)
	if err != nil || strings.Join(got.Session.Factors, "+") != "password+recovery" {
		t.Fatalf("session: %v %+v", err, got)
	}
	if d, _ := e.svc.ListDevices(ctx, "bob", ""); len(d) != 0 {
		t.Fatalf("a recovery code must revoke every trusted device, %d left", len(d))
	}
	lr, _ = e.svc.Login(ctx, "bob", pw, waClient)
	if _, err := e.svc.CompleteLogin(ctx, lr.Challenge.ID, SecondFactor{Method: "recovery", Code: codes[0]}, false, waClient); !errors.Is(err, ErrInvalidSecondFactor) {
		t.Fatalf("a recovery code must work once: %v", err)
	}
}

func TestStepUpWithTOTPAndFactorRemoval(t *testing.T) {
	e := newEnvCfg(t, Config{Require2FA: "all"}, idents())
	ctx := context.Background()
	tok, a, secret, _ := signInWithTOTP(t, e, "bob")
	if e.svc.HasStepUp(&a.Session) {
		t.Fatal("a fresh session has no step-up window")
	}

	if err := e.svc.TOTPRemove(ctx, a, waClient); !errors.Is(err, ErrLastFactor) {
		t.Fatalf("last factor under policy all: %v", err)
	}
	ch, err := e.svc.StepUpBegin(ctx, a, waClient)
	if err != nil || len(ch.Methods) == 0 || ch.WebAuthn != nil {
		t.Fatalf("stepup begin: %v %+v", err, ch)
	}
	if err := e.svc.StepUp(ctx, a, ch.ID, "whatever", SecondFactor{Method: "password"}, waClient); !errors.Is(err, ErrInvalidSecondFactor) {
		t.Fatalf("password step-up must be refused when a factor exists: %v", err)
	}
	if err := e.svc.StepUp(ctx, a, "bogus", "", SecondFactor{Method: "totp", Code: "000000"}, waClient); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("unknown challenge: %v", err)
	}
	if err := e.svc.StepUp(ctx, a, ch.ID, "", SecondFactor{Method: "totp", Code: "000000"}, waClient); !errors.Is(err, ErrInvalidSecondFactor) {
		t.Fatalf("wrong code: %v", err)
	}
	if err := e.svc.StepUp(ctx, a, ch.ID, "", SecondFactor{Method: "totp", Code: totpCode(e, secret)}, waClient); err != nil {
		t.Fatalf("step-up: %v", err)
	}
	got, err := e.svc.Authenticate(ctx, tok)
	if err != nil || !e.svc.HasStepUp(&got.Session) {
		t.Fatalf("step-up window missing: %v %+v", err, got)
	}
	e.clk.Advance(stepUpWindow + time.Second)
	got, _ = e.svc.Authenticate(ctx, tok)
	if e.svc.HasStepUp(&got.Session) {
		t.Fatal("the step-up window must expire")
	}
	// the challenge was consumed
	if err := e.svc.StepUp(ctx, a, ch.ID, "", SecondFactor{Method: "totp", Code: totpCode(e, secret)}, waClient); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("used step-up challenge: %v", err)
	}
}

func registerPasskey(t *testing.T, e *env, a *Authenticated, au *webauthntest.Authenticator, label string) *Passkey {
	t.Helper()
	ctx := context.Background()
	ch, err := e.svc.PasskeyRegisterBegin(ctx, a, waClient)
	if err != nil {
		t.Fatalf("register begin: %v", err)
	}
	att, cd := au.Register(waChallenge(t, ch))
	pk, err := e.svc.PasskeyRegisterFinish(ctx, a, ch.ID, label, &Attestation{AttestationObject: att, ClientDataJSON: cd}, waClient)
	if err != nil {
		t.Fatalf("register finish: %v", err)
	}
	return pk
}

func TestPasskeyEnrolmentLoginAndFlagging(t *testing.T) {
	e := newEnvCfg(t, Config{Require2FA: "all", AllowPasskeySole: true}, idents())
	ctx := context.Background()
	e.enrol(t, "bob", pw)
	r, err := e.svc.Login(ctx, "bob", pw, waClient)
	if err != nil || !r.Session.EnrollmentRequired {
		t.Fatalf("enrolment-only login: %v %+v", err, r)
	}
	a := &Authenticated{Session: r.Session, Role: r.Role}
	au := webauthntest.New(t, "nas.lan", "https://nas.lan")

	// begin returns the creation options with the relying party and no exclusions
	ch, err := e.svc.PasskeyRegisterBegin(ctx, a, waClient)
	if err != nil || ch.WebAuthn == nil || ch.ID == "" {
		t.Fatalf("register begin: %v %+v", err, ch)
	}
	rp, _ := ch.WebAuthn["rp"].(map[string]any)
	if rp["id"] != "nas.lan" || rp["name"] != "Yubeos" {
		t.Fatalf("rp: %+v", ch.WebAuthn["rp"])
	}
	if exc, _ := ch.WebAuthn["excludeCredentials"].([]map[string]any); len(exc) != 0 {
		t.Fatalf("excludeCredentials: %+v", ch.WebAuthn["excludeCredentials"])
	}
	// a bad challenge id, a foreign challenge and a bad attestation are refused
	att, cd := au.Register(waChallenge(t, ch))
	if _, err := e.svc.PasskeyRegisterFinish(ctx, a, "bogus", "x", &Attestation{AttestationObject: att, ClientDataJSON: cd}, waClient); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("unknown challenge: %v", err)
	}
	_, aliceSess, err := e.svc.Sessions.Create(ctx, CreateParams{Username: "alice", UID: 1000, Role: identity.Admin, Origin: netx.Local, CredEpoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	alice := &Authenticated{Session: aliceSess, Role: identity.Admin}
	if _, err := e.svc.PasskeyRegisterFinish(ctx, alice, ch.ID, "x", &Attestation{AttestationObject: att, ClientDataJSON: cd}, waClient); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("another user's challenge: %v", err)
	}
	ch, _ = e.svc.PasskeyRegisterBegin(ctx, a, waClient)
	if _, err := e.svc.PasskeyRegisterFinish(ctx, a, ch.ID, "x", &Attestation{AttestationObject: []byte{0xff}, ClientDataJSON: []byte("junk")}, waClient); err == nil {
		t.Fatal("bad attestation must fail")
	}

	pk := registerPasskey(t, e, a, au, "Chiave")
	if pk.ID != webauthn.B64(au.ID) || pk.Label != "Chiave" || pk.CreatedAt.IsZero() {
		t.Fatalf("passkey: %+v", pk)
	}
	au2 := webauthntest.New(t, "nas.lan", "https://nas.lan")
	pk2 := registerPasskey(t, e, a, au2, "")
	if !strings.HasPrefix(pk2.Label, "Passkey ") {
		t.Fatalf("default label: %q", pk2.Label)
	}
	list, err := e.svc.ListPasskeys(ctx, "bob")
	if err != nil || len(list) != 2 || list[0].ID != pk.ID {
		t.Fatalf("list: %v %+v", err, list)
	}
	fi, err := e.svc.Factors(ctx, a)
	if err != nil || fi.TOTP || len(fi.Passkeys) != 2 || fi.RecoveryLeft != 0 || !fi.Required {
		t.Fatalf("factors: %+v %v", fi, err)
	}
	if got, err := e.svc.Authenticate(ctx, r.Token); err != nil || got.Session.EnrollmentRequired {
		t.Fatalf("a passkey must end the enrolment requirement: %v %+v", err, got)
	}

	// usernameless login with the passkey
	ch, err = e.svc.PasskeyLoginBegin(ctx, waClient)
	if err != nil || len(ch.Methods) != 1 || ch.Methods[0] != "webauthn" || ch.WebAuthn == nil {
		t.Fatalf("passkey login begin: %v %+v", err, ch)
	}
	res, err := e.svc.PasskeyLoginFinish(ctx, ch.ID, assertion(au, waChallenge(t, ch)), false, waClient)
	if err != nil || res.Token == "" {
		t.Fatalf("passkey login: %v %+v", err, res)
	}
	got, err := e.svc.Authenticate(ctx, res.Token)
	if err != nil || strings.Join(got.Session.Factors, "+") != "passkey" {
		t.Fatalf("session: %v %+v", err, got)
	}

	// a signature counter that does not increase flags the credential
	ch, _ = e.svc.PasskeyLoginBegin(ctx, waClient)
	chal := waChallenge(t, ch)
	ad, cdj, sig := au.AssertWithCount(chal)
	if _, err := e.svc.PasskeyLoginFinish(ctx, ch.ID, &Assertion{RawID: au.ID, AuthenticatorData: ad, ClientDataJSON: cdj, Signature: sig}, false, waClient); !errors.Is(err, ErrFlagged) {
		t.Fatalf("counter regression: %v", err)
	}
	if list, _ := e.svc.ListPasskeys(ctx, "bob"); !list[0].Flagged || list[1].Flagged {
		t.Fatalf("flag state: %+v", list)
	}
	ch, _ = e.svc.PasskeyLoginBegin(ctx, waClient)
	if _, err := e.svc.PasskeyLoginFinish(ctx, ch.ID, assertion(au, waChallenge(t, ch)), false, waClient); !errors.Is(err, ErrFlagged) {
		t.Fatalf("a flagged passkey stays blocked: %v", err)
	}

	// an unknown credential and another user's credential are refused
	stranger := webauthntest.New(t, "nas.lan", "https://nas.lan")
	ch, _ = e.svc.PasskeyLoginBegin(ctx, waClient)
	if _, err := e.svc.PasskeyLoginFinish(ctx, ch.ID, assertion(stranger, waChallenge(t, ch)), false, waClient); !errors.Is(err, ErrInvalidSecondFactor) {
		t.Fatalf("unknown credential: %v", err)
	}
	chal = webauthn.NewChallenge()
	if _, err := e.svc.checkAssertion(ctx, "alice", chal, assertion(au2, chal), waClient); !errors.Is(err, ErrInvalidSecondFactor) {
		t.Fatalf("credential of another user: %v", err)
	}

	// password + passkey as the second factor, through the WebAuthn endpoints
	lr, err := e.svc.Login(ctx, "bob", pw, waClient)
	if err != nil || lr.Challenge == nil {
		t.Fatalf("login: %v %+v", err, lr)
	}
	ch, err = e.svc.WebAuthnLoginBegin(ctx, lr.Challenge.ID, waClient)
	if err != nil || ch.ID != lr.Challenge.ID || ch.WebAuthn == nil {
		t.Fatalf("webauthn login begin: %v %+v", err, ch)
	}
	if allow, _ := ch.WebAuthn["allowCredentials"].([]map[string]any); len(allow) != 1 {
		t.Fatalf("allowCredentials must list the unflagged passkey only: %+v", ch.WebAuthn["allowCredentials"])
	}
	res, err = e.svc.WebAuthnLoginFinish(ctx, ch.ID, assertion(au2, waChallenge(t, ch)), false, waClient)
	if err != nil || res.Token == "" {
		t.Fatalf("password + passkey: %v %+v", err, res)
	}
	got, err = e.svc.Authenticate(ctx, res.Token)
	if err != nil || strings.Join(got.Session.Factors, "+") != "password+passkey" {
		t.Fatalf("session factors: %v %+v", err, got)
	}
	if _, err := e.svc.WebAuthnLoginBegin(ctx, "bogus", waClient); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("unknown challenge: %v", err)
	}
	if _, err := e.svc.WebAuthnLoginFinish(ctx, "bogus", assertion(au2, webauthn.NewChallenge()), false, waClient); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("unknown challenge finish: %v", err)
	}
}

func TestPasskeyPolicyLimitsAndRemoval(t *testing.T) {
	ctx := context.Background()

	// sole-passkey login needs the option
	e0 := newEnvCfg(t, Config{Require2FA: "all"}, idents())
	if _, err := e0.svc.PasskeyLoginBegin(ctx, waClient); !errors.Is(err, ErrPasskeyNotSole) {
		t.Fatalf("passkey begin without the option: %v", err)
	}
	if _, err := e0.svc.PasskeyLoginFinish(ctx, "x", nil, false, waClient); !errors.Is(err, ErrPasskeyNotSole) {
		t.Fatalf("passkey finish without the option: %v", err)
	}

	// a banned remote address cannot use a passkey
	e := newEnvCfg(t, Config{Require2FA: "all", AllowPasskeySole: true}, idents())
	e.enrol(t, "bob", pw)
	r, _ := e.svc.Login(ctx, "bob", pw, waClient)
	a := &Authenticated{Session: r.Session, Role: r.Role}
	au := webauthntest.New(t, "nas.lan", "https://nas.lan")
	registerPasskey(t, e, a, au, "K")
	remoteWA := waClient
	remoteWA.IP, remoteWA.Origin = "203.0.113.50", netx.Remote
	for i := 0; i < 21; i++ {
		_, _, _ = e.svc.throttle.Failure(ctx, "ghost"+string(rune('a'+i)), remoteWA.IP, netx.Remote, "x")
	}
	ch, err := e.svc.PasskeyLoginBegin(ctx, remoteWA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PasskeyLoginFinish(ctx, ch.ID, assertion(au, waChallenge(t, ch)), false, remoteWA); err == nil {
		t.Fatal("a banned address must not sign in")
	} else if _, ok := err.(*BannedError); !ok {
		t.Fatalf("want BannedError, got %v", err)
	}

	// a disabled account cannot sign in with its passkey
	ids := idents()
	e2 := newEnvCfg(t, Config{Require2FA: "all", AllowPasskeySole: true}, ids)
	e2.enrol(t, "bob", pw)
	r, _ = e2.svc.Login(ctx, "bob", pw, waClient)
	au2 := webauthntest.New(t, "nas.lan", "https://nas.lan")
	registerPasskey(t, e2, &Authenticated{Session: r.Session, Role: r.Role}, au2, "K")
	ch, _ = e2.svc.PasskeyLoginBegin(ctx, waClient)
	chal := waChallenge(t, ch)
	ids["bob"] = identity.Info{Username: "bob", UID: 1001, Role: identity.User, Enabled: false, Source: identity.SourceLinux}
	if _, err := e2.svc.PasskeyLoginFinish(ctx, ch.ID, assertion(au2, chal), false, waClient); !errors.Is(err, ErrInvalidSecondFactor) {
		t.Fatalf("a disabled account must not sign in with its passkey: %v", err)
	}

	// too many passkeys
	e4 := newEnvCfg(t, Config{Require2FA: "all", AllowPasskeySole: true}, idents())
	e4.enrol(t, "bob", pw)
	r, _ = e4.svc.Login(ctx, "bob", pw, waClient)
	a = &Authenticated{Session: r.Session, Role: r.Role}
	for i := 0; i < maxPasskeysPerUS; i++ {
		registerPasskey(t, e4, a, webauthntest.New(t, "nas.lan", "https://nas.lan"), "K")
	}
	if _, err := e4.svc.PasskeyRegisterBegin(ctx, a, waClient); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("eleventh passkey must be refused: %v", err)
	}

	// removal: bad id, another user's passkey, own passkey, second time, last factor
	e5 := newEnvCfg(t, Config{Require2FA: "all", AllowPasskeySole: true}, idents())
	e5.enrol(t, "bob", pw)
	r, _ = e5.svc.Login(ctx, "bob", pw, waClient)
	ab := &Authenticated{Session: r.Session, Role: r.Role}
	pk := registerPasskey(t, e5, ab, webauthntest.New(t, "nas.lan", "https://nas.lan"), "K")
	registerPasskey(t, e5, ab, webauthntest.New(t, "nas.lan", "https://nas.lan"), "K2")
	_, aliceSess, _ := e5.svc.Sessions.Create(ctx, CreateParams{Username: "alice", UID: 1000, Role: identity.Admin, Origin: netx.Local, CredEpoch: 1})
	alice := &Authenticated{Session: aliceSess, Role: identity.Admin}
	if ok, err := e5.svc.RemovePasskey(ctx, ab, "!!!not-base64", waClient); ok || err != nil {
		t.Fatalf("bad id: %v %v", ok, err)
	}
	if ok, err := e5.svc.RemovePasskey(ctx, alice, pk.ID, waClient); ok || err != nil {
		t.Fatalf("another user's passkey: %v %v", ok, err)
	}
	if ok, err := e5.svc.RemovePasskey(ctx, ab, pk.ID, waClient); !ok || err != nil {
		t.Fatalf("own passkey: %v %v", ok, err)
	}
	if ok, _ := e5.svc.RemovePasskey(ctx, ab, pk.ID, waClient); ok {
		t.Fatal("removing twice must report false")
	}
	left, err := e5.svc.ListPasskeys(ctx, "bob")
	if err != nil || len(left) != 1 {
		t.Fatalf("one passkey must remain: %v %+v", err, left)
	}
	if _, err := e5.svc.RemovePasskey(ctx, ab, left[0].ID, waClient); !errors.Is(err, ErrLastFactor) {
		t.Fatalf("the last factor cannot be removed: %v", err)
	}
}

func TestTOTPRemoveAndRecoveryRegenerate(t *testing.T) {
	e := newEnvCfg(t, Config{Require2FA: "all"}, idents())
	ctx := context.Background()
	_, a, _, _ := signInWithTOTP(t, e, "bob")
	if _, err := e.svc.RecoveryRegenerate(ctx, a, waClient); err != nil {
		t.Fatalf("regenerate: %v", err)
	}
	// policy no longer demands a factor: the last one can be removed
	e.svc.cfg.Require2FA = "none"
	if err := e.svc.TOTPRemove(ctx, a, waClient); err != nil {
		t.Fatalf("remove: %v", err)
	}
	fi, err := e.svc.Factors(ctx, a)
	if err != nil || fi.TOTP || fi.Required {
		t.Fatalf("factors after removal: %+v %v", fi, err)
	}
}
