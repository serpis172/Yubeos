import { render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TerminalView } from "./TerminalView";

// xterm needs a real layout engine; only the socket lifecycle is under test.
vi.mock("@xterm/xterm", () => ({
  Terminal: class {
    cols = 80; rows = 24;
    loadAddon() {} open() {} focus() {} write() {} reset() {} dispose() {}
    onData() { return { dispose() {} }; }
  },
}));
vi.mock("@xterm/addon-fit", () => ({ FitAddon: class { fit() {} } }));
vi.mock("@xterm/addon-web-links", () => ({ WebLinksAddon: class {} }));
vi.mock("@xterm/xterm/css/xterm.css", () => ({}));

class FakeSocket {
  static OPEN = 1;
  static all: FakeSocket[] = [];
  readyState = 0;
  binaryType = "";
  onopen: (() => void) | null = null;
  onclose: (() => void) | null = null;
  onmessage: ((e: unknown) => void) | null = null;
  onerror: (() => void) | null = null;
  constructor(public url: string) { FakeSocket.all.push(this); }
  send() {}
  close() { this.readyState = 3; }
  open() { this.readyState = 1; this.onopen?.(); }
  drop() { this.readyState = 3; this.onclose?.(); }
}

describe("TerminalView reconnects", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    FakeSocket.all = [];
    vi.stubGlobal("WebSocket", FakeSocket);
    vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  });
  afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

  it("gives up on a session that opened once but is gone for good, and tells the page", () => {
    const states: string[] = [];
    const onExit = vi.fn();
    render(<TerminalView id="t1" onState={(s) => states.push(s)} onExit={onExit} />);
    FakeSocket.all[0]!.open();
    expect(states.at(-1)).toBe("live");
    for (let i = 0; i < 8; i++) {
      FakeSocket.all.at(-1)!.drop();
      expect(states.at(-1)).toBe("reconnecting");
      vi.advanceTimersByTime(10_000);
    }
    expect(onExit).not.toHaveBeenCalled();
    FakeSocket.all.at(-1)!.drop();
    expect(states.at(-1)).toBe("ended");
    expect(onExit).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(60_000);
    expect(FakeSocket.all).toHaveLength(9); // no further attempts
  });

  it("a successful reconnect resets the failure count", () => {
    const states: string[] = [];
    render(<TerminalView id="t1" onState={(s) => states.push(s)} onExit={() => {}} />);
    FakeSocket.all[0]!.open();
    for (let round = 0; round < 3; round++) {
      for (let i = 0; i < 5; i++) { FakeSocket.all.at(-1)!.drop(); vi.advanceTimersByTime(10_000); }
      FakeSocket.all.at(-1)!.open(); // back online: counter starts again
    }
    expect(states.at(-1)).toBe("live");
  });
});
