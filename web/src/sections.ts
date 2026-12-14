import type { Component } from 'vue'
import { Bell, Boxes, Cloud, Database, FolderOpen, HardDrive, History, LayoutDashboard, Settings } from '@lucide/vue'

// The sections of byonas, in the order of the menu.

export type Section = 'overview' | 'storage' | 'disks' | 'shares' | 'backups' | 'cloud' | 'apps' | 'alerts' | 'system'

export const SECTIONS: { id: Section; label: string; icon: Component }[] = [
  { id: 'overview', label: 'Overview', icon: LayoutDashboard },
  { id: 'storage', label: 'Storage', icon: Database },
  { id: 'disks', label: 'Disks', icon: HardDrive },
  { id: 'shares', label: 'Shares', icon: FolderOpen },
  { id: 'backups', label: 'Backups', icon: History },
  { id: 'cloud', label: 'Cloud', icon: Cloud },
  { id: 'apps', label: 'Apps', icon: Boxes },
  { id: 'alerts', label: 'Alerts', icon: Bell },
  { id: 'system', label: 'System', icon: Settings },
]
