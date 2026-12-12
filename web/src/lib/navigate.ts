/**
 * A full page load, used where the client cache and the router state must be dropped: after sign-out and after
 * revoking every session. Wrapped in a function so a test can replace it: `window.location` cannot be stubbed in a VM
 * context (`vi.stubGlobal("location", …)` throws "Cannot redefine property").
 */
export function hardNavigate(to: string): void {
  window.location.assign(to);
}
