import type { ReactNode } from "react";
import styles from "./DataTable.module.css";

export interface Column<T> {
  key: string;
  header: ReactNode;
  /** Accessible name for a column whose visible header is empty or a glyph (an actions column). */
  headerLabel?: string;
  render: (row: T) => ReactNode;
  align?: "left" | "right" | "center";
  /** Extra class for the header cell and every body cell of this column (`nowrap`, a fixed width, a sticky end). */
  className?: string;
}

export interface DataTableProps<T> {
  columns: Column<T>[];
  rows: T[];
  rowKey: (row: T) => string;
  caption?: ReactNode;
  empty?: ReactNode;
  className?: string;
  /** Minimum width in px: a table that must stay readable instead of wrapping one word per line. */
  minWidth?: number;
  rowClassName?: (row: T) => string | undefined;
}

/**
 * One table for every page (docs/UI-DESIGN.md §3). Columns decide what a cell shows, so a page never repeats the
 * `<table>`/`<thead>`/`<tbody>` markup, the header styling or the empty state.
 */
export function DataTable<T>({ columns, rows, rowKey, caption, empty, className, minWidth, rowClassName }: DataTableProps<T>) {
  const wrap = [styles.wrap, className ?? ""].filter(Boolean).join(" ");
  if (rows.length === 0 && empty) {
    return <div className={[styles.empty, className ?? ""].filter(Boolean).join(" ")}>{empty}</div>;
  }
  const cell = (c: Column<T>) => [c.align ? styles[c.align] : "", c.className ?? ""].filter(Boolean).join(" ") || undefined;
  return (
    // The wrapper scrolls horizontally on narrow screens; axe requires a scrollable region to be keyboard reachable.
    // eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex
    <div className={wrap} role="region" aria-label={typeof caption === "string" ? caption : undefined} tabIndex={0}>
      <table className={styles.table} style={minWidth ? { minWidth } : undefined}>
        {caption && <caption className={styles.caption}>{caption}</caption>}
        <thead>
          <tr>
            {columns.map((c) => (
              <th key={c.key} className={cell(c)} aria-label={c.headerLabel}>{c.header}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={rowKey(r)} className={rowClassName?.(r) || undefined}>
              {columns.map((c) => (
                <td key={c.key} className={cell(c)}>{c.render(r)}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
