# @putnami/codehost-protocol

TypeScript binding of the Putnami code-host vocabulary: the slugs `github`,
`gitlab` and `generic`, each host's change-request noun and prefix, diff-tab
label and public defaults, and the marker of the Putnami note.

Use this package when you need:

- to say "pull request" or "merge request", and `#5` or `!5`, for a slug
- the default host or API of github.com or gitlab.com
- to find Putnami's note among the notes of a change request

Do not use this package for:

- defining or changing the vocabulary: that is `protocols/codehost`, and a
  change lands in its `vocabulary.json`, its Go table and this package together
- calling a code host's API: it holds words and defaults only

## Methods

| Export | Purpose |
|--------|---------|
| `CODEHOST_SLUG`, `CODEHOST_SLUGS`, `isCodeHostSlug(slug)` | The slugs `github`, `gitlab`, `generic` |
| `lookupCodeHost(slug)` / `codeHostVocabulary(slug)` | A host's vocabulary; for an unknown slug, `undefined` / the `generic` one |
| `changeRequestLabel(slug, number)` | The noun, the prefix and the number, as in `merge request !12` |
| `PUTNAMI_NOTE_MARKER`, `isPutnamiNote(body)` | Find Putnami's note among a change request's notes |
| `CODEHOST_VOCABULARIES`, `CodeHostVocabulary` | Every host's noun, prefix, diff-tab label and public defaults |

## Example

```ts
import { CODEHOST_SLUG, changeRequestLabel, isPutnamiNote, lookupCodeHost } from '@putnami/codehost-protocol';

changeRequestLabel(CODEHOST_SLUG.gitlab, 7); // 'merge request !7'
lookupCodeHost('bitbucket'); // undefined: not a code-host slug
isPutnamiNote('<!-- putnami-observe:summary -->\n...'); // true
```
