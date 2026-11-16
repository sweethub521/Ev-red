import {
  Brain,
  Bug,
  LayoutDashboard,
  type LucideIcon,
  Settings2,
  Target,
  Trophy,
  FileOutput,
} from "lucide-react";

export type NavBadge = "new" | "soon";

export interface NavSubItem {
  id: string;
  title: string;
  url: string;
  icon?: LucideIcon;
  badge?: NavBadge;
  disabled?: boolean;
  newTab?: boolean;
}

interface NavItemBase {
  id: string;
  title: string;
  icon?: LucideIcon;
  badge?: NavBadge;
  disabled?: boolean;
  newTab?: boolean;
}

export interface NavMainLinkItem extends NavItemBase {
  url: string;
  subItems?: never;
}

export interface NavMainParentItem extends NavItemBase {
  subItems: NavSubItem[];
}

export type NavMainItem = NavMainLinkItem | NavMainParentItem;

export interface NavGroup {
  id: number;
  label?: string;
  items: NavMainItem[];
}

export const sidebarItems: NavGroup[] = [
  {
    id: 1,
    label: "作战中心",
    items: [
      { id: "dashboard", title: "作战指挥台", url: "/dashboard", icon: LayoutDashboard },
      { id: "competition", title: "比赛中心", url: "/function/competition", icon: Trophy },
      { id: "tasks", title: "攻击任务", url: "/function/tasks", icon: Target },
      { id: "findings", title: "证据与发现", url: "/function/findings", icon: Bug },
      { id: "exports", title: "结果导出", url: "/function/competition", icon: FileOutput },
    ],
  },
  {
    id: 2,
    label: "控制与配置",
    items: [
      { id: "llm", title: "模型与密钥", url: "/system/llm", icon: Brain },
      { id: "settings", title: "系统设置", url: "/system/settings", icon: Settings2 },
    ],
  },
];

// Rebuild display labels when the active language changes; IDs and URLs stay stable.
export function getSidebarItems(t: (key: string) => string): NavGroup[] {
  // Ev-red owns this compact information architecture.  Keep the parameter for
  // callers that share the old navigation contract, but do not translate brand
  // copy through the upstream catalogue.
  void t;
  return sidebarItems;
}
