**Every control answers the press at once, and a menu opens and closes from the button that owns
it.** A press used to turn into a scale only after the element had settled, a menu appeared from
nowhere with no origin and vanished the frame it closed, and Escape closed it without giving the
keyboard focus back. The press now lands on pointer-down for buttons, chips, folder rows, row
actions and menu triggers, as a small scale plus a small step in opacity, and it never touches
layout. Menus and popovers — the row's move menu, the folder tree's actions, the composer's address
suggestions — grow from their trigger's own corner on a short spring-like curve, and leave along the
same path with the enter running backwards; Escape closes one and puts the focus back on the button.
Draft save, send and the undo window confirm themselves once with one short rise, never a loop. With
`prefers-reduced-motion` set, the slide becomes a cross-fade and a press stops scaling; with
`prefers-reduced-transparency` set, the top bar becomes a solid surface. The focus ring follows each
theme's own accent, so it is visible on paper, on dark and on midnight. The measured inbox parity is
unchanged. No schema change. [#146](https://github.com/muava12/pl_mail/issues/146)
