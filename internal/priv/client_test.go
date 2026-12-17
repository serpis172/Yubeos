package priv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func serveOnce(t *testing.T, handler func(req Request) Response) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "priv.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var req Request
				if err := ReadFrame(c, &req); err != nil {
					return
				}
				_ = WriteFrame(c, handler(req))
			}(conn)
		}
	}()
	return sock
}

func TestClientCallSuccessErrorAndDecode(t *testing.T) {
	sock := serveOnce(t, func(req Request) Response {
		switch req.Method {
		case "echo":
			var in struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &in)
			res, _ := json.Marshal(map[string]string{"hello": in.Name})
			return Response{JSONRPC: "2.0", ID: req.ID, Result: res}
		case "fail":
			return Response{JSONRPC: "2.0", ID: req.ID, Error: Errorf(CodeInvalidParams, "bad request")}
		default:
			return Response{JSONRPC: "2.0", ID: req.ID}
		}
	})
	c := &Client{Socket: sock}
	var out map[string]string
	if err := c.Call(context.Background(), "echo", Meta{Actor: "alice"}, map[string]string{"name": "bob"}, &out); err != nil || out["hello"] != "bob" {
		t.Fatalf("echo = %v %v", out, err)
	}
	// An error frame becomes a *Error carrying the stable code.
	err := c.Call(context.Background(), "fail", Meta{}, nil, nil)
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != CodeInvalidParams || pe.Message != "bad request" {
		t.Fatalf("fail = %v", err)
	}
	// A result that does not fit the destination is an error, not a silent zero.
	if err := c.Call(context.Background(), "echo", Meta{}, map[string]string{"name": "x"}, &struct {
		A chan int `json:"hello"`
	}{}); err == nil {
		t.Fatal("an unmarshalable result must error")
	}
	// Parameters that cannot be marshalled never reach the socket.
	if err := c.Call(context.Background(), "echo", Meta{}, map[string]any{"bad": make(chan int)}, nil); err == nil {
		t.Fatal("unmarshalable params must error")
	}
	// Empty result leaves the destination alone.
	var n int
	if err := c.Call(context.Background(), "empty", Meta{}, nil, &n); err != nil || n != 0 {
		t.Fatalf("empty result = %d %v", n, err)
	}
	// Direct helpers used by privd.Direct.
	var direct struct {
		A int `json:"a"`
	}
	if err := DecodeResponse(Response{Result: json.RawMessage(`{"a":7}`)}, &direct); err != nil || direct.A != 7 {
		t.Fatalf("DecodeResponse = %+v %v", direct, err)
	}
	if err := DecodeResponse(Response{Result: json.RawMessage(`{"a":7}`)}, nil); err != nil {
		t.Fatalf("DecodeResponse nil result = %v", err)
	}
	if err := DecodeResponse(Response{Error: Errorf(CodeForbidden, "no")}, &direct); err == nil {
		t.Fatal("DecodeResponse must return the response error")
	}
}

func TestClientUnavailableAndTimeout(t *testing.T) {
	// A missing socket is reported as the stable unavailable error.
	if err := NewClient(filepath.Join(t.TempDir(), "missing.sock")).Call(context.Background(), "x", Meta{}, nil, nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing socket = %v, want ErrUnavailable", err)
	}
	// A helper that accepts but never answers times out with the stable timeout code.
	sock := filepath.Join(t.TempDir(), "slow.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		time.Sleep(300 * time.Millisecond)
	}()
	c := NewClient(sock)
	c.Timeout = 40 * time.Millisecond
	err = c.Call(context.Background(), "slow", Meta{}, nil, nil)
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != CodeTimeout {
		t.Fatalf("timeout = %v, want code timeout", err)
	}
	_ = ln.Close()
	<-done
}

func TestClientCallFDPassesTheDescriptor(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "fd.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	tmp, err := os.CreateTemp(t.TempDir(), "fd-payload")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tmp.WriteString("hello fd"); err != nil {
		t.Fatal(err)
	}
	if _, err := tmp.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	defer tmp.Close()
	fd := int(tmp.Fd())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var req Request
		if ReadFrame(c, &req) != nil {
			return
		}
		_ = WriteFrame(c, Response{JSONRPC: "2.0", ID: req.ID, Result: json.RawMessage(`{"ok":true}`)})
		rights := syscall.UnixRights(fd)
		_, _, _ = c.(*net.UnixConn).WriteMsgUnix([]byte{0}, rights, nil)
	}()
	f, err := NewClient(sock).CallFD(context.Background(), "pty.spawn", Meta{}, nil, nil)
	<-done
	if err != nil {
		t.Fatalf("CallFD = %v", err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil || string(b) != "hello fd" {
		t.Fatalf("descriptor content = %q, %v", b, err)
	}
}

func TestClientCallFDSkipsTheDescriptorOnAnError(t *testing.T) {
	sock := serveOnce(t, func(req Request) Response {
		return Response{JSONRPC: "2.0", ID: req.ID, Error: Errorf(CodeForbidden, "denied")}
	})
	f, err := NewClient(sock).CallFD(context.Background(), "pty.spawn", Meta{}, nil, nil)
	var pe *Error
	if f != nil || !errors.As(err, &pe) || pe.Code != CodeForbidden {
		t.Fatalf("CallFD error = %v %v", f, err)
	}
}
