import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { isServerEvent, useEvents, useEventsConnected } from "./events";

/** The smallest WebSocket the hook needs: it records the url and lets a test push a frame. */
class FakeSocket {
  static last: FakeSocket | null = null;
  url: string;
  closed = false;
  onopen: (() => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;

  constructor(url: string) {
    this.url = url;
    FakeSocket.last = this;
  }

  close() {
    if (this.closed) return;
    this.closed = true;
    this.onclose?.();
  }

  emit(value: unknown) {
    this.onmessage?.({ data: JSON.stringify(value) });
  }
}

afterEach(() => {
  FakeSocket.last = null;
  vi.unstubAllGlobals();
});

describe("useEvents", () => {
  it("opens one socket for the topics and forwards real frames", () => {
    vi.stubGlobal("WebSocket", FakeSocket);
    const seen: string[] = [];
    renderHook(() => useEvents(["job"], (e) => seen.push(e.topic)));

    const ws = FakeSocket.last;
    expect(ws?.url).toContain("/ws/events?topics=job");

    act(() => ws?.emit({ topic: "hello", topics: ["job"] }));
    act(() => ws?.emit({ topic: "dropped", count: 2 }));
    expect(seen).toEqual([]);
    act(() => ws?.emit({ topic: "job", data: { id: "j1" } }));
    expect(seen).toEqual(["job"]);
  });

  it("closes the socket on unmount and does not reconnect", () => {
    vi.stubGlobal("WebSocket", FakeSocket);
    const { unmount } = renderHook(() => useEvents(["alert"], () => {}));
    const ws = FakeSocket.last;
    unmount();
    expect(ws?.closed).toBe(true);
    expect(FakeSocket.last).toBe(ws); // no second socket after the unmount
  });

  it("does not connect while disabled", () => {
    vi.stubGlobal("WebSocket", FakeSocket);
    renderHook(() => useEvents(["job"], () => {}, false));
    expect(FakeSocket.last).toBeNull();
  });

  it("treats hello, dropped and an empty topic as not news", () => {
    expect(isServerEvent({ topic: "hello" })).toBe(false);
    expect(isServerEvent({ topic: "dropped", count: 1 })).toBe(false);
    expect(isServerEvent({ topic: "" })).toBe(false);
    expect(isServerEvent({ topic: "job", data: {} })).toBe(true);
  });

  it("shares one socket for the same topics and reports whether it is open", () => {
    vi.stubGlobal("WebSocket", FakeSocket);
    const first = renderHook(() => useEvents(["job"], () => {}));
    const second = renderHook(() => useEvents(["job"], () => {}));
    const ws = FakeSocket.last;
    expect(ws?.url).toContain("/ws/events?topics=job");
    const conn = renderHook(() => useEventsConnected(["job"]));
    expect(conn.result.current).toBe(false);

    act(() => ws?.onopen?.());
    expect(conn.result.current).toBe(true);

    first.unmount();
    expect(ws?.closed).toBe(false); // the second listener still holds the socket open
    act(() => ws?.onclose?.());
    expect(conn.result.current).toBe(false);
    second.unmount();
    conn.unmount();
  });
});
