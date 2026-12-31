# Changelog

## 0.3.0 (2026-12-29)

Changed behaviour (scripts may need a look):
- New exit code 8: the sender cannot send now (mailbox paused, a free mailbox's daily cap used, workspace suspended). These used to exit 3 (auth) or 6 (rate limited).
- New exit code 9: the API refused the request (403) for a reason other than the credential, such as sending from a domain that is not verified yet. These used to exit 3. Exit 3 now means the key itself is the problem: invalid, revoked, expired or restricted (401), or missing a permission (403 `missing_permission` / `invalid_permission`).
- `sendio doctor` checks whether each mailbox can send, fails on a paused one and exits 1 when any check fails (`--strict`: also on warnings). In human mode the problem is shown once.
- Every API request now gives up after 60s (exit 4, code `request_timeout`); `--request-timeout` / `SENDIO_REQUEST_TIMEOUT` changes it. Streams are bounded only while they connect.
- `sendio templates pull` no longer overwrites files you changed since the last pull or push: it stops and lists them (`--force` to overwrite). It keeps `.sendio-state.json` in each folder.
- `sendio templates push` checks every folder before sending anything and lists every problem by folder (unknown meta.json fields such as `fallback`, a variable without `type`, an empty template.html). A refusal part way names the template and prints what was already pushed.
- `sendio agent setup` writes the Cursor rule only with `--target cursor` (into the current folder or `--project-dir`), and says whether each install is for you or for one project.
- Update commands with nothing to change exit 2 instead of returning the unchanged object.
- Removed `sendio mailboxes update` (its only flag was `--warmup-enabled`), `--verify` on `sendio contacts imports create | start` and `--verification-status` on `sendio contacts list`, and the `warmup_enabled` column of `sendio mailboxes list`: mailbox warmup and email verification of contacts are not offered yet. The API still accepts these fields, e.g. through `sendio api` or `--data`.
- `sendio contacts import` refuses an empty file, a `--delimiter` other than `, ; | tab` and `--segment` / `--topic` values that are not ids before uploading; with `--no-header`, `--column email=0` is column 0.

Fixed:
- `sendio inbox create` (and the MCP tool `free_inbox_create`) made free inboxes on send.io's development relay, so `sendio inbox connect` could not attach them to a workspace. New inboxes are now made on the production relay, `https://relay.sendiomail.com`, as `name@org.sendiomail.com`. Inboxes you already have keep working on the relay they were made on; to attach one to a workspace, create a new inbox.

New:
- `sendio billing transactions --kind` (and the MCP `list-credit-transactions` tool) accepts `subscription` and `expiry`. The Free plan's credits, given at sign-up and each month on the sign-up date, are kind `subscription`; `welcome` is the first free credits of accounts made before this change.
- `sendio contacts import --wait --strict` exits 1 when rows failed (otherwise a warning).
- `sendio contacts imports create` matches the CSV header without `--column-map`.
- `sendio api -X <method>`; shell completion of flag values, profile names and ids; `sendio commands --json` marks required flags, lists flag values, group flags (`inbox --relay`) and the environment variables.
- `sendio trigger` sends contact.unsubscribed, domain.created, domain.deleted and topic.* test events; `--list` names the events with no test sample yet.
- `sendio open` adds cli, mailboxes, unibox, billing and integrations.
- Rule-based segments: `sendio segments create --type rule --rule '{"type":"and","rules":[...]}'` (with `--run-automations` to start automations for the first build), `sendio segments update --rule ...`, `sendio segments list --type rule|manual`. New `sendio segments preview --rule ... [--segment-id <id>]` counts who a rule matches without saving it, and `sendio segments recount <id>` checks every contact again now.
- New `sendio events import` loads event history (`--events` items `{event, email | contact_id, last_at, first_at?, count?}`) for segment rules; `sendio events send --occurred-at` backdates an event by up to 7 days.
- Contact properties take the types `boolean` and `date` besides `string` and `number`.
- Conditions (segment rules and automation conditions) now read a text value compared with `true` or `false` as Go's ParseBool does, whichever side holds the text: a stored `"1"`, `"t"` or `"TRUE"` equals `true` (and `"0"`, `"f"`, `"FALSE"` equal `false`). Before, a stored text value matched a rule's `true` only when it was exactly `"true"`, so an existing automation condition on such a property can now match.

Fixed:
- `sendio automations stop` says what it does (no new runs, runs in progress finish) and takes `--cancel-running` to cancel them too; `sendio events update <event> --schema null` removes an event's schema; `contact_id` is a contact id, not an email (use `--email`).
- `--dry-run` no longer shows any characters of the key: the Authorization header reads `Bearer mx_…`.
- `sendio open`, the doctor `app_url` and the top-up link used send.io (a 404) instead of app.send.io; `SENDIO_APP_URL` overrides.
- `sendio inbox create --name --org` after `sendio inbox check` failed with "taken"; reasons are in plain words.
- `sendio login --device --timeout` said the code expired when only the local timeout ran out (now exit 7, `login_timeout`).
- Unknown flags and commands printed JSON errors with `--agent no`.
- `sendio logs tail --method FOO` waited silently; `--tag` with a character the API refuses now names the allowed ones.
- Test events: email.delivered says provider `ses`, email.received has no `email_id` and has an `inbox_id`, as real ones.
- `automations http import --n8n` read a node without `typeVersion` as version 1 (a POST with a body became a GET with none); it now reads it by its parameter names and warns.
- Template version commands say whether the template or the version is missing.
- Human mode: `billing pricing` shows credits and prices, `billing balance` the daily limit in lines, `broadcasts list` status and paused_at (no empty subject column), `broadcasts pause/resume/continue` one line.

## 0.2.0 (2026-11-18)

- New `sendio transactional` commands for transactional emails (a saved send of a published template, sent by id): `create`, `list` (alias `ls`), `get`, `update`, `delete` (aliases `rm`, `remove`), `test` and `stats`. Tracking is off by default; `--track-opens` and `--track-clicks` turn it on.
- `sendio emails send --transactional tx_... --var CODE=123456 --to ada@example.com` sends a transactional email. The transactional email sets the sender, subject and content, so `--from`, `--subject`, `--reply-to`, `--html`, `--text` and `--template` are refused with it.
- Deprecated: `sendio emails send --template` (sending a template by template id). Use a transactional email instead; `--template` still works for now.
- New `sendio templates publish-impact` shows what a publish changes for a template's transactional emails.
- New `sendio broadcasts pause`, `resume` and `continue`.
- `sendio domains` shows each DNS record's `host` (what to type into the DNS provider, relative to the DNS zone) and prints the DNS zone.
- The free inbox flags more risky attachment types (for example `.html`, `.svg`, `.sh`, `.dmg`), the same list as the web console.

## 0.1.0 (2026-11-10)

First public release.
