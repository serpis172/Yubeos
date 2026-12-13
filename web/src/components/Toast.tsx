import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useT } from "../i18n";
import styles from "./Toast.module.css";

/** A short message about something that finished while the user was reading another page (A-16). */
export type ToastKind = "info" | "success" | "error";
type ToastItem = { id: number; kind: ToastKind; text: string };
type ToastApi = { push: (text: string, kind?: ToastKind) => void };

/** Outside a provider the call is a no-op, so a page can be rendered alone in a test. */
const Ctx = createContext<ToastApi>({ push: () => {} });

export const useToast = (): ToastApi => useContext(Ctx);

/** An error stays longer: the user needs time to read what failed. */
const LIFETIME_MS: Record<ToastKind, number> = { info: 6_000, success: 6_000, error: 10_000 };

function ToastCard({ item, onClose }: { item: ToastItem; onClose: (id: number) => void }) {
  const t = useT();
  useEffect(() => {
    const timer = setTimeout(() => onClose(item.id), LIFETIME_MS[item.kind]);
    return () => clearTimeout(timer);
  }, [item.id, item.kind, onClose]);
  return (
    <div className={`${styles.toast} ${styles[item.kind]}`}>
      <span className={styles.text}>{item.text}</span>
      <button type="button" className={styles.close} aria-label={t("toast.dismiss")} onClick={() => onClose(item.id)}>×</button>
    </div>
  );
}

/**
 * Hosts the toasts of the whole app. The region is a polite live region, so a screen reader announces a finished job
 * without taking the focus away from what the user is doing. At most four toasts stay on screen.
 */
export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([]);
  const next = useRef(1);

  const dismiss = useCallback((id: number) => setItems((list) => list.filter((x) => x.id !== id)), []);
  const push = useCallback((text: string, kind: ToastKind = "info") => {
    const id = next.current++;
    setItems((list) => [...list.slice(-3), { id, kind, text }]);
  }, []);
  const api = useMemo(() => ({ push }), [push]);

  return (
    <Ctx.Provider value={api}>
      {children}
      {/* No empty live region in the page: it would show up as a landmark with nothing in it. */}
      {items.length > 0 && (
        <div className={styles.region} role="status" aria-live="polite">
          {items.map((item) => <ToastCard key={item.id} item={item} onClose={dismiss} />)}
        </div>
      )}
    </Ctx.Provider>
  );
}
