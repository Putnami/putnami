<!--
The title and this body become the squash commit on main. Title: Conventional
Commits, `type(scope): summary`. Body: plain paragraphs, no Markdown heading,
1500 bytes at most, which is what `putnami change finalize` publishes. Say why
the change is needed, what changes for a reader of the history, and what it
deletes. When a decision, a spec, an architecture rule or a budget stopped or
redirected the change, add one line per rule: `Stopped-by: <kind>:<id> - what
it changed`. When the change updates such a record because it does better, add
`Revises: <kind>:<id> - the evidence`. Put a blank line before each of these
lines, or change finalize joins it to the line above. Keep the lines that
apply, delete the others. End with `Closes <issue URL>`, or `Refs <issue URL>`
for one part of an issue. Run `./putnamiw lint,test,build,validate --impacted`
first. No line names an agent: no generated-by footer, co-author trailer or
session link.
Replace this comment with the body.
-->

Why the change is needed.

What changes for a reader of the history, and what it deletes, or "Deletes
nothing."

Stopped-by: decision:<id> - what it changed

Revises: spec:<id> - the evidence

Closes https://github.com/Putnami/putnami/issues/
