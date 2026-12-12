/*
 * The folder tree, as data (#88).
 *
 * The server answers a flat list of folders, each with the counters its mailbox
 * row already stores and the id of the folder that holds it (Mailbox/get's
 * parentId, read from the paths — server/internal/jmap/mail/mailbox_set.go). The
 * sidebar draws that as a tree, and the move menu draws it as an indented list,
 * so both read the same two pure functions here.
 *
 * This module holds no React: web/src/ui/folderTree.test.mjs imports it with
 * node --test, and a helper that touched the DOM could not be tested that way.
 */

/** One folder as GET /api/mail/folders answers it. */
export type Folder = {
  id: string
  name: string
  /** The folder that holds this one. Absent at the top of the tree. */
  parentId?: string
  /** Mailbox/get's role, e.g. "inbox" or "trash". A folder with a role is the
   *  account's own reference to it, so it can be neither renamed nor destroyed. */
  role?: string
  total: number
  unread: number
}

/** One folder with the folders it holds, in the order the tree draws them. */
export type FolderNode = Folder & {
  /** How deep in the tree: 0 at the top, 1 inside a top-level folder, and so on. */
  depth: number
  children: FolderNode[]
}

/** How many levels of nesting are remembered. A cycle in the data would
 *  otherwise recurse for ever; a tree this deep is not a mail folder tree. */
const MAX_DEPTH = 12

/**
 * buildFolderTree turns the flat list into the tree the sidebar draws.
 *
 * A folder whose parent is not in the list is drawn at the top: the mail is in
 * it, and a folder that vanished from the sidebar would hide that. The order is
 * the name's, so the tree does not move when a message is counted.
 */
export function buildFolderTree(folders: Folder[]): FolderNode[] {
  const nodes = new Map<string, FolderNode>()
  for (const folder of folders) {
    nodes.set(folder.id, { ...folder, depth: 0, children: [] })
  }

  // Which folder holds which, decided one edge at a time and only while that
  // edge keeps the result a forest. A folder whose parent would close the ring
  // stays at the top instead of vanishing: the mail is in it either way.
  const parentOf = new Map<string, string>()
  for (const folder of folders) {
    const parent = folder.parentId === undefined ? undefined : nodes.get(folder.parentId)
    if (parent === undefined || parent.id === folder.id) continue

    const seen = new Set<string>([folder.id])
    let cursor: string | undefined = parent.id
    let acyclic = true
    while (cursor !== undefined) {
      if (seen.has(cursor)) {
        acyclic = false
        break
      }
      seen.add(cursor)
      cursor = parentOf.get(cursor)
    }
    if (acyclic) parentOf.set(folder.id, parent.id)
  }

  const roots: FolderNode[] = []
  for (const node of nodes.values()) {
    const parentID = parentOf.get(node.id)
    const parent = parentID === undefined ? undefined : nodes.get(parentID)
    if (parent === undefined) {
      roots.push(node)
      continue
    }
    parent.children.push(node)
  }

  // The depth is set on the way down, after the sort, so it matches what the
  // rendered tree shows.
  const sort = (list: FolderNode[]): void => {
    list.sort((left, right) => left.name.localeCompare(right.name) || Number(left.id) - Number(right.id))
    for (const node of list) sort(node.children)
  }
  const walk = (list: FolderNode[], depth: number): void => {
    if (depth > MAX_DEPTH) return
    for (const node of list) {
      node.depth = depth
      walk(node.children, depth + 1)
    }
  }
  sort(roots)
  walk(roots, 0)

  return roots
}

/**
 * flattenTree is the same tree in drawing order, which is what the move menu
 * needs: one row per folder, indented by depth, so "Work / Invoices" is a choice
 * a person can make in a list without a tree widget.
 */
export function flattenTree(nodes: FolderNode[]): FolderNode[] {
  const out: FolderNode[] = []
  const walk = (list: FolderNode[]): void => {
    for (const node of list) {
      out.push(node)
      walk(node.children)
    }
  }
  walk(nodes)
  return out
}

/**
 * folderLabel is the name a menu shows for one folder: its own name, and the
 * names of the folders above it, because "Invoices" alone is ambiguous when two
 * parents have one.
 */
export function folderLabel(folders: Folder[], id: string): string {
  const byID = new Map(folders.map((folder) => [folder.id, folder]))
  const parts: string[] = []
  const seen = new Set<string>()
  let current = byID.get(id)
  while (current !== undefined && !seen.has(current.id)) {
    seen.add(current.id)
    parts.unshift(current.name)
    current = current.parentId === undefined ? undefined : byID.get(current.parentId)
  }
  return parts.join(' / ')
}

/**
 * systemFolder reports whether a folder is one the account keeps for itself: a
 * folder with a role, or the one called INBOX. The server refuses to rename or
 * destroy a folder with a role, and the sidebar already draws Inbox, Starred,
 * Sent and Drafts above the tree, so the tree leaves these out instead of
 * offering an action that cannot work.
 */
export function systemFolder(folder: Folder): boolean {
  if ((folder.role ?? '') !== '') return true
  return folder.name.trim().toLowerCase() === 'inbox'
}

/** treeFolders is the folders the sidebar's tree draws: everything the account
 *  keeps for the person to file mail into. A folder inside a system folder is
 *  still drawn, at the top of the tree (buildFolderTree). */
export function treeFolders(folders: Folder[]): Folder[] {
  return folders.filter((folder) => !systemFolder(folder))
}
