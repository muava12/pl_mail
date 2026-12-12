// The folder tree is the one piece of the sidebar that is read from the server
// and arranged here, so it is tested here and not in a browser.
//
//   node --test web/src/ui/folderTree.test.mjs
//
// Every case starts from the flat list Mailbox/get answers, because that is what
// the route hands the page: a tree the test built itself would prove nothing
// about the arrangement.
import assert from 'node:assert/strict'
import test from 'node:test'

import { buildFolderTree, flattenTree, folderLabel, systemFolder, treeFolders } from './folderTree.ts'

const flat = [
  { id: '1', name: 'INBOX', total: 12, unread: 3 },
  { id: '2', name: 'Work', total: 4, unread: 1 },
  { id: '3', name: 'Invoices', parentId: '2', total: 2, unread: 2 },
  { id: '4', name: '2026', parentId: '3', total: 1, unread: 0 },
  { id: '5', name: 'Trips', total: 0, unread: 0 },
]

test('the flat list becomes a tree in name order', () => {
  const tree = buildFolderTree(flat)

  assert.deepEqual(
    tree.map((node) => node.name),
    ['INBOX', 'Trips', 'Work'],
  )
  const work = tree.find((node) => node.id === '2')
  assert.deepEqual(
    work.children.map((node) => node.name),
    ['Invoices'],
  )
  assert.deepEqual(
    work.children[0].children.map((node) => node.name),
    ['2026'],
  )
})

test('the depth says where a folder sits, and the move menu draws that order', () => {
  const rows = flattenTree(buildFolderTree(flat))

  assert.deepEqual(
    rows.map((row) => [row.name, row.depth]),
    [
      ['INBOX', 0],
      ['Trips', 0],
      ['Work', 0],
      ['Invoices', 1],
      ['2026', 2],
    ],
  )
})

// A folder whose parent is not in the list is still drawn: the mail in it is
// real, and a folder that vanished from the sidebar would hide it.
test('a folder with an unknown parent is drawn at the top', () => {
  const tree = buildFolderTree([
    { id: '7', name: 'Orphan', parentId: '404', total: 1, unread: 1 },
    { id: '8', name: 'Root', total: 0, unread: 0 },
  ])

  assert.deepEqual(
    tree.map((node) => node.name),
    ['Orphan', 'Root'],
  )
  assert.equal(tree[0].depth, 0)
})

// A cycle in the data must not recurse for ever, and must not lose the folders.
test('a cycle does not recurse for ever', () => {
  const tree = buildFolderTree([
    { id: '9', name: 'A', parentId: '10', total: 1, unread: 0 },
    { id: '10', name: 'B', parentId: '9', total: 1, unread: 0 },
  ])

  assert.ok(flattenTree(tree).length >= 2)
})

test('the counters travel with the folder', () => {
  const tree = buildFolderTree(flat)
  const work = tree.find((node) => node.id === '2')

  assert.equal(work.total, 4)
  assert.equal(work.unread, 1)
  assert.equal(work.children[0].unread, 2)
})

test('a label names the folders above it', () => {
  assert.equal(folderLabel(flat, '4'), 'Work / Invoices / 2026')
  assert.equal(folderLabel(flat, '5'), 'Trips')
  assert.equal(folderLabel(flat, '404'), '')
})

test('the tree leaves out the folders the account keeps for itself', () => {
  const boxes = [
    ...flat,
    { id: '6', name: 'Trash', role: 'trash', total: 3, unread: 0 },
    { id: '11', name: 'inbox', total: 0, unread: 0 },
  ]

  assert.deepEqual(
    treeFolders(boxes).map((folder) => folder.name),
    ['Work', 'Invoices', '2026', 'Trips'],
  )
  assert.equal(systemFolder({ id: '6', name: 'Trash', role: 'trash', total: 0, unread: 0 }), true)
  assert.equal(systemFolder({ id: '2', name: 'Work', total: 0, unread: 0 }), false)
})
