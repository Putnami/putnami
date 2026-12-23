# Current gaps

What the current Putnami release does not do for a migrated app, and what
to do meanwhile. Each workaround in the code says so in a comment that
names its gap, so a search finds it once the gap closes. Check each row
against the installed release before you apply it: a row whose behavior no
longer shows needs no workaround.

| Gap | What to do meanwhile |
|---|---|
| The router does not follow `history.pushState` calls the app makes itself | `migrate` writes `src/lib/history.ts` and imports it where the app calls them; it lists each such module, since a call then acts as a back or forward step ([mapping.md](mapping.md#nextnavigation-nextlink-and-friends)) |
| A compiled executable started outside its project folder finds no static folder | Start it from the project folder |
