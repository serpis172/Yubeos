import { fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { useFocusTrap } from "./useFocusTrap";

/** A dialog with three controls, opened by a button, so the hook can be observed from the outside. */
function App() {
  const [open, setOpen] = useState(false);
  const trap = useFocusTrap<HTMLDivElement>(open);
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>open</button>
      {open && (
        <div ref={trap} tabIndex={-1} role="dialog" aria-label="probe">
          <button type="button" onClick={() => setOpen(false)}>first</button>
          <button type="button">second</button>
          <button type="button">last</button>
        </div>
      )}
    </>
  );
}

it("takes the focus, wraps at both ends and gives it back", async () => {
  render(<App />);
  const opener = screen.getByRole("button", { name: "open" });
  opener.focus();
  fireEvent.click(opener);

  const first = screen.getByRole("button", { name: "first" });
  const last = screen.getByRole("button", { name: "last" });
  expect(first).toHaveFocus();

  last.focus();
  fireEvent.keyDown(document, { key: "Tab" });
  expect(first).toHaveFocus();

  first.focus();
  fireEvent.keyDown(document, { key: "Tab", shiftKey: true });
  expect(last).toHaveFocus();

  // A focus that starts outside the dialog (a click on the backdrop, say) is pulled back on the next Tab.
  opener.focus();
  fireEvent.keyDown(document, { key: "Tab", shiftKey: true });
  expect(last).toHaveFocus();

  fireEvent.click(screen.getByRole("button", { name: "first" }));
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(opener).toHaveFocus();
});

it("leaves Escape to the dialog that owns it", () => {
  const onEscape = vi.fn();
  function EscapeProbe() {
    const trap = useFocusTrap<HTMLDivElement>(true, onEscape);
    return <div ref={trap} tabIndex={-1} role="dialog" aria-label="probe"><button type="button">only</button></div>;
  }
  render(<EscapeProbe />);
  fireEvent.keyDown(document, { key: "Escape" });
  expect(onEscape).toHaveBeenCalledTimes(1);
});
