**The calendar's week view writes on the grid itself: click a slot, drag a block, resize its edge,
and undo what you just did.** The month view opens on a day, and the new week view opens on a day
and an hour: a click on an empty slot makes a 30 minute event that starts at the quarter hour under
the pointer, with the title ready for you. A drag on a block moves it to another time or another
day, a drag on its bottom edge changes how long it lasts, and both snap to fifteen minutes. Nothing
is written while you drag; the change is submitted once, when you let go, and a failed request
leaves the block exactly where the database has it. When a drag or a resize has landed, an **Undo**
bar says what it did, and its button puts the block back on the times it had. A save the server
refuses no longer just snaps the form back: the reason is drawn beside the field it is about, and
the values you typed are still the ones the form holds. A repeating occurrence dragged or resized
moves every occurrence of its series; the exceptions that would move one of them are not decided
yet. No schema change. [#216](https://github.com/muava12/pl_mail/issues/216)
