# ADR-0004: React + TypeScript SPA, no component kit

**Status:** Accepted · **Date:** 2026-11-11

## Context
Need a rich, real-time, themeable UI (charts, tables, terminal) with strong ecosystem support for xterm.js and data tables.

## Decision
React 19 + TypeScript (strict) + Vite; TanStack Query/Table, Zustand, uPlot, xterm.js, Radix primitives, i18next; CSS Modules over design tokens. Built assets embedded into `yubeosd`. OpenAPI-generated client.

**As built (2026-12-16):** the stack actually used is React 19, TypeScript, Vite, React Router, TanStack Query, xterm.js, qrcode and self-hosted fonts; charts are hand-rolled SVG, tables use the shared `DataTable`, and `en`/`it` use the hand-rolled i18n layer with `Intl.PluralRules`, a dynamic import per dictionary (only the active language is downloaded) and a key gate (i18next exception in [UI-DESIGN §5](../UI-DESIGN.md#5-internationalisation-and-formatting)). TanStack Table, Zustand, uPlot and Radix are not dependencies. The API client is generated into `api.gen.ts` with a typed facade in `client.ts` over the transport-only `api.ts` (A-E07).

## Consequences
Large ecosystem and contributor pool; discipline needed to keep bundles small. No UI kit means more component work but total control of theming and TrueNAS-like look.

## Alternatives considered
Svelte/Solid: smaller bundles, smaller ecosystem for terminal/table/a11y primitives. Angular (TrueNAS): heavy. HTMX/server-rendered: poor fit for live dashboards and terminals.
