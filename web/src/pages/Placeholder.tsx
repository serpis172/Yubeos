import { useEffect } from "react";
import { useLocation } from "react-router-dom";
import { allNavItems } from "../shell/nav";
import { useT, type Key } from "../i18n";
import styles from "../shell/Shell.module.css";

/** Stand-in for a route that this build does not implement (see docs/ROADMAP.md). Strings come from the dictionary. */
export function Placeholder() {
  const t = useT();
  const { pathname } = useLocation();
  const item = allNavItems.find((i) => i.to === pathname);
  const label = item ? t(`nav.${item.id}` as Key) : t("placeholder.notFound");
  useEffect(() => {
    document.title = `${label} · Yubeos`;
  }, [label]);
  return (
    <section className={styles.card}>
      <h1>{label}</h1>
      <p>{item ? t("placeholder.body") : t("placeholder.missing")}</p>
    </section>
  );
}
