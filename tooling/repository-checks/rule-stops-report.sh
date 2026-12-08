#!/usr/bin/env bash
# Prints the three counts that tell whether this repository's rules help:
#
#   tooling/repository-checks/rule-stops-report.sh [--since YYYY-MM-DD] [--items <file>]
#
# A pull request records what a rule did to it in its body (.agents/constraints.md,
# .github/PULL_REQUEST_TEMPLATE.md): a `Stopped-by: <kind>:<id> - ...` line when
# a decision, a spec, an architecture rule or a budget stopped or redirected it,
# and a `Revises: <kind>:<id> - ...` line when it updates such a record because
# it does better. The owner labels a stopped pull request `rule/useful` or
# `rule/in-the-way`. The report counts, over the period:
#
#   - stopped pull requests marked useful, marked in the way, and not marked yet;
#   - merged pull requests that revise a record.
#
# --since defaults to 28 days ago. The pull requests come from the GitHub search
# API through `gh`; --items reads them instead from a file that holds a JSON
# array of {number, created_at, merged_at, body, labels: [{name}]}, as the tests
# do. A stop counts in the period it was opened, a revision in the period it
# merged. Each record line stands in its own paragraph: change finalize joins
# a line that touches the one before it.
# REPOSITORY names the repository, Putnami/putnami by default.
set -euo pipefail

since="$(date -u -d '28 days ago' +%Y-%m-%d 2>/dev/null || date -u -v-28d +%Y-%m-%d)"
items=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --since) since="$2"; shift 2 ;;
    --items) items="$2"; shift 2 ;;
    *) echo "rule-stops-report.sh: unknown argument $1" >&2; exit 2 ;;
  esac
done
if [[ ! "$since" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]]; then
  echo "rule-stops-report.sh: --since takes a date, YYYY-MM-DD" >&2
  exit 2
fi
repository="${REPOSITORY:-Putnami/putnami}"

# search prints the pull requests a GitHub search query matches, one JSON
# object per line. The search only narrows the set: the counts below read the
# lines themselves, so a body that merely mentions the words is not counted.
# A failed call, an incomplete result or more matches than the search API
# returns stops the report: a partial count would read as a true one.
search() {
  local page=1 response total
  while :; do
    response="$(gh api -X GET search/issues -f q="$1" -f per_page=100 -f page="$page")" ||
      { echo "rule-stops-report.sh: the GitHub search failed: $1" >&2; exit 1; }
    if [[ "$(jq -r '.incomplete_results' <<<"$response")" != "false" ]]; then
      echo "rule-stops-report.sh: the GitHub search answered an incomplete result: $1" >&2
      exit 1
    fi
    total="$(jq -r '.total_count' <<<"$response")"
    if (( total > 1000 )); then
      echo "rule-stops-report.sh: $total pull requests match, past the 1000 the search returns; pass a later --since: $1" >&2
      exit 1
    fi
    jq -c '.items[] | {number, created_at, merged_at: .pull_request.merged_at, body, labels: [.labels[] | {name}]}' <<<"$response"
    (( page * 100 >= total )) && break
    page=$((page + 1))
  done
}

if [[ -n "$items" ]]; then
  all="$(jq -c '.[]' "$items")"
else
  stops="$(search "repo:$repository is:pr created:>=$since \"Stopped-by\" in:body")"
  revisions="$(search "repo:$repository is:pr is:merged merged:>=$since \"Revises\" in:body")"
  all="$stops"$'\n'"$revisions"
fi

printf '%s\n' "$all" | jq -rs --arg since "$since" '
  # A record line names a kind and an id, never the template placeholder.
  def records($prefix; $kinds): (.body // "") | [scan("(?m)^" + $prefix + " (" + $kinds + "):(?!<)\\S+ - ")] | length > 0;
  def labelled($name): any(.labels[]?; .name == $name);
  (map(select(. != null)) | unique_by(.number)) as $prs
  | ($prs | map(select(records("Stopped-by:"; "decision|spec|architecture|budget") and .created_at[:10] >= $since))) as $stopped
  | ($prs | map(select(records("Revises:"; "decision|spec|architecture|budget|adr") and .merged_at != null and .merged_at[:10] >= $since))) as $revised
  | ($stopped | map(select(labelled("rule/useful"))) | length) as $useful
  | ($stopped | map(select(labelled("rule/in-the-way"))) | length) as $inTheWay
  | "Since \($since):",
    "  stopped, marked useful:     \($useful)",
    "  stopped, marked in the way: \($inTheWay)",
    "  stopped, not marked yet:    \($stopped | map(select((labelled("rule/useful") or labelled("rule/in-the-way")) | not)) | length)",
    "  merged revisions:           \($revised | length)"
'
