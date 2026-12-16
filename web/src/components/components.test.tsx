import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import {
  Badge, Breadcrumb, Card, ConfirmDialog, CoreHeatGrid, DataTable, Dialog, Drawer,
  EmptyState, Field, Gauge, JobProgress, Menu, Sparkline, StatTile, Tabs, Tooltip, TreeRow,
} from "./index";

describe("shared components", () => {
  it("renders Card with title", () => {
    render(<Card title="T">body</Card>);
    expect(screen.getByText("T")).toBeInTheDocument();
    expect(screen.getByText("body")).toBeInTheDocument();
  });
  it("renders Badge", () => {
    render(<Badge tone="ok">ok</Badge>);
    expect(screen.getByText("ok")).toBeInTheDocument();
  });
  it("renders EmptyState", () => {
    render(<EmptyState title="none" action={<button>x</button>} />);
    expect(screen.getByText("none")).toBeInTheDocument();
  });
  it("Breadcrumb clicks", async () => {
    const fn = vi.fn();
    render(<Breadcrumb items={[{ label: "a", onClick: fn }, { label: "b" }]} />);
    await userEvent.click(screen.getByRole("button", { name: "a" }));
    expect(fn).toHaveBeenCalled();
  });
  it("Field renders label", () => {
    render(<Field label="L"><input /></Field>);
    expect(screen.getByText("L")).toBeInTheDocument();
  });
  it("Tabs switches", async () => {
    render(<Tabs items={[{ id: "a", label: "A", content: "ca" }, { id: "b", label: "B", content: "cb" }]} />);
    expect(screen.getByText("ca")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("tab", { name: "B" }));
    expect(screen.getByText("cb")).toBeInTheDocument();
  });
  it("Tooltip shows on hover", async () => {
    render(<Tooltip content="tip"><button>btn</button></Tooltip>);
    await userEvent.hover(screen.getByRole("button", { name: "btn" }));
    expect(await screen.findByRole("tooltip")).toBeInTheDocument();
  });
  it("Dialog opens and closes", async () => {
    const onClose = vi.fn();
    render(<Dialog open onClose={onClose} title="D">x</Dialog>);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    expect(onClose).toHaveBeenCalled();
  });
  it("ConfirmDialog typed confirm", async () => {
    const onConfirm = vi.fn();
    render(<ConfirmDialog open onClose={() => {}} confirmText="yes" onConfirm={onConfirm} />);
    const btn = screen.getByRole("button", { name: "Confirm" });
    expect(btn).toBeDisabled();
    await userEvent.type(screen.getByRole("textbox"), "yes");
    expect(btn).not.toBeDisabled();
  });
  it("Menu opens with named entries and closes on Escape", async () => {
    render(<Menu label="Actions" context="a.txt" entries={[{ label: "Open", onSelect: () => {} }, { label: "Delete", danger: true }]} />);
    const trigger = screen.getByRole("button", { name: "Actions: a.txt" });
    await userEvent.click(trigger);
    expect(screen.getByRole("menu", { name: "Actions: a.txt" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Open" })).toHaveFocus();
    await userEvent.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Delete" })).toHaveFocus();
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });
  it("Drawer opens", () => {
    render(<Drawer open onClose={() => {}} title="D">x</Drawer>);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });
  it("StatTile renders", () => {
    render(<StatTile label="L" value="42" />);
    expect(screen.getByText("42")).toBeInTheDocument();
  });
  it("Gauge renders percent", () => {
    render(<Gauge value={50} />);
    expect(screen.getByRole("img")).toBeInTheDocument();
  });
  it("Sparkline renders svg", () => {
    const { container } = render(<Sparkline values={[1, 2, 3]} />);
    expect(container.querySelector("svg")).toBeInTheDocument();
  });
  it("DataTable renders rows", () => {
    render(<DataTable columns={[{ key: "n", header: "Name", render: (r: { n: string }) => r.n }]} rows={[{ n: "a" }]} rowKey={(r) => r.n} />);
    expect(screen.getByText("a")).toBeInTheDocument();
  });
  it("TreeRow renders", () => {
    render(<TreeRow>child</TreeRow>);
    expect(screen.getByText("child")).toBeInTheDocument();
  });
  it("CoreHeatGrid renders cells", () => {
    const { container } = render(<CoreHeatGrid values={[10, 90]} />);
    expect(container.querySelectorAll("div > div").length).toBeGreaterThanOrEqual(2);
  });
  it("JobProgress renders", () => {
    render(<JobProgress value={40} label="j" />);
    expect(screen.getByText("j")).toBeInTheDocument();
  });
});
