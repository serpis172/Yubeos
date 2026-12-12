/**
 * Navigation model derived from the hand-drawn sidebar sketch (docs/UI-DESIGN.md §1). There is no phase number here:
 * the roadmap moved on and a stale number was printed by the placeholder (A-E12). Every entry below has a page.
 */
export interface NavItem {
  id: string;
  label: string;
  to: string;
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
      { id: "dashboard", label: "Dashboard", to: "/", icon: "dashboard", module: "dashboard" },
      { id: "alerts", label: "Alerts", to: "/alerts", icon: "shield", module: "dashboard" },
      { id: "files", label: "File Explorer", to: "/files", icon: "folder", module: "files" },
      { id: "disks", label: "Disk Manager", to: "/disks", icon: "disk", module: "disks" },
      { id: "sharing", label: "Sharing", to: "/sharing", icon: "folder", module: "sharing" },
      { id: "terminal", label: "Terminal", to: "/terminal", icon: "terminal", module: "terminal" },
      { id: "vms", label: "Virtual Machines", to: "/vms", icon: "vms", module: "vms" },
    ],
  },
  {
    id: "ecosystem",
    items: [
      { id: "addons", label: "Add-ons", to: "/addons", icon: "puzzle", module: "addons" },
      { id: "repo-papers", label: "Repo-Papers", to: "/repo-papers", icon: "book", module: "repopapers" },
    ],
  },
  // Installed add-ons are injected here at runtime from /api/v1/addons (Phase 7).
  {
    id: "settings",
    items: [
      { id: "appearance", label: "Appearance", to: "/settings/appearance", icon: "palette" },
      { id: "security", label: "Security", to: "/settings/security", icon: "shield", module: "security" },
      { id: "access", label: "Access", to: "/settings/access", icon: "shield", module: "access" },
      { id: "audit", label: "Audit log", to: "/audit", icon: "shield", admin: true },
      { id: "system", label: "System", to: "/settings/system", icon: "info" },
    ],
  },
];

export const allNavItems: NavItem[] = navGroups.flatMap((g) => g.items);
