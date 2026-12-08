package addons

import (
	"context"
	"errors"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

// errCaller returns a fixed helper error, so the log mapping can be checked without the helper.
type errCaller struct{ err error }

func (c errCaller) Call(context.Context, string, priv.Meta, any, any) error { return c.err }

// TestPrivLogsMapsHelperNotFound keeps "no such add-on" a typed outcome: the code the helper returned decides it,
// not the wording of the message.
func TestPrivLogsMapsHelperNotFound(t *testing.T) {
	_, err := PrivLogs{Caller: errCaller{priv.Errorf(priv.CodeNotFound, "add-on package not found")}}.Logs(context.Background(), "ghost", 10)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("not-found code gives %v, want ErrNotFound", err)
	}

	// Docker refused the log of a package that exists: a failure upstream, never a 404, even though the text says
	// "not found" too.
	_, err = PrivLogs{Caller: errCaller{priv.Errorf(priv.CodeUnavailable, "compose logs failed: container not found")}}.Logs(context.Background(), "flaky", 10)
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("unavailable code gives %v, want a plain failure", err)
	}
	var pe *priv.Error
	if !errors.As(err, &pe) || pe.Code != priv.CodeUnavailable {
		t.Fatalf("helper error was swallowed: %v", err)
	}
}
