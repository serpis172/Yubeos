/** Navigation model derived from the hand-drawn sidebar sketch (docs/UI-DESIGN.md §1). */
export interface NavItem {
  id: string;
  label: string;
  to: string;
  /** Roadmap phase in which the page becomes real; shown on placeholders. */
  phase: number;
  icon: IconName;
  /** Access module that must be enabled for the account (docs/modules/access.md §7); empty = always visible. */
  module?: string;
  /** Administrator-only entry: the API answers 403 to everyone else, so the sidebar hides it too. */
  admin?: boolean;
}

export type IconName =
  | "dashboard" | "folder" | "disk" | "terminal" | "vms" | "puzzle" | "book" | "palette" | "shield" | "info";

export interface NavGroup {
  id: string;
  items: NavItem[];
}

export const navGroups: NavGroup[] = [
  {
    id: "core",
    items: [
      { id: "dashboard", label: "Dashboard", to: "/", phase: 2, icon: "dashboard", module: "dashboard" },
      { id: "files", label: "File Explorer", to: "/files", phase: 4, icon: "folder", module: "files" },
      { id: "disks", label: "Disk Manager", to: "/disks", phase: 5, icon: "disk", module: "disks" },
      { id: "sharing", label: "Sharing", to: "/sharing", phase: 6, icon: "folder", module: "sharing" },
      { id: "terminal", label: "Terminal", to: "/terminal", phase: 3, icon: "terminal", module: "terminal" },
      { id: "vms", label: "Virtual Machines", to: "/vms", phase: 9, icon: "vms", module: "vms" },
    ],
  },
  {
    id: "ecosystem",
    items: [
      { id: "addons", label: "Add-ons", to: "/addons", phase: 7, icon: "puzzle", module: "addons" },
      { id: "repo-papers", label: "Repo-Papers", to: "/repo-papers", phase: 8, icon: "book", module: "repopapers" },
    ],
  },
  // Installed add-ons are injected here at runtime from /api/v1/addons (Phase 7).
  {
    id: "settings",
    items: [
      { id: "appearance", label: "Appearance", to: "/settings/appearance", phase: 1, icon: "palette" },
      { id: "security", label: "Security", to: "/settings/security", phase: 1, icon: "shield", module: "security" },
      { id: "access", label: "Access", to: "/settings/access", phase: 4, icon: "shield", module: "access" },
      { id: "audit", label: "Audit log", to: "/audit", phase: 9, icon: "shield", admin: true },
      { id: "system", label: "System", to: "/settings/system", phase: 1, icon: "info" },
    ],
  },
];

export const allNavItems: NavItem[] = navGroups.flatMap((g) => g.items);
