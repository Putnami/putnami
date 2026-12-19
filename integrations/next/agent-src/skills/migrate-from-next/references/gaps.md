# Current gaps

What the current Putnami release does not do for a migrated app, and what
to do meanwhile. Each workaround in the code says so in a comment that
names its gap, so a search finds it once the gap closes. Check each row
against the installed release before you apply it: a row whose behavior no
longer shows needs no workaround.

| Gap | What to do meanwhile |
|---|---|
| The router does not follow `history.pushState` calls the app makes itself | Patch `pushState` and `replaceState` in the navigation module ([mapping.md](mapping.md)) |
| A compiled executable started outside its project folder finds no static folder | Start it from the project folder |
