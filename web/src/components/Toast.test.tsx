import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ToastProvider, useToast } from "./Toast";
import { LoadError } from "./LoadError";

function Pusher() {
  const { push } = useToast();
  return <button type="button" onClick={() => push("Backup finished.", "success")}>push</button>;
}

it("shows a pushed toast in a polite live region and closes it", async () => {
  const user = userEvent.setup();
  render(<ToastProvider><Pusher /></ToastProvider>);

  await user.click(screen.getByRole("button", { name: "push" }));
  expect(screen.getByRole("status")).toHaveTextContent("Backup finished.");

  await user.click(screen.getByRole("button", { name: "Dismiss this message" }));
  expect(screen.queryByText("Backup finished.")).not.toBeInTheDocument();
});

it("calls the retry of an error line and shows the message otherwise", async () => {
  const user = userEvent.setup();
  const retry = vi.fn();
  const { rerender } = render(<LoadError message="Could not load the pools." onRetry={retry} />);

  expect(screen.getByRole("alert")).toHaveTextContent("Could not load the pools.");
  await user.click(screen.getByRole("button", { name: "Try again" }));
  expect(retry).toHaveBeenCalledTimes(1);

  rerender(<LoadError message="Could not load the pools." />);
  expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
});
