# PRM JSON API reference

**Status**: reference of what exists (read-only). Audience: clients of the `prm`
module and anyone porting it. Every route, field, status code and default in
this document is read from `internal/prm/api/*.go`, `internal/prm/store/*.go`
and `internal/prm/store/migrations/*.sql`. This is a description of the contract
as it is shipped, not a redesign: where the code is silent or surprising, that
is said plainly rather than smoothed over.

The design decisions behind this module (why identity lives in CardDAV, why the
change log exists) are in `docs/SPEC.md`. This document is the JSON surface.

---

## 1. What the module is

The `prm` module stores the personal-relationship state that cannot live in a
vCard: notes, important dates, reminders, logged activities and tasks, plus
relationships, gifts, debts, pets, life events and a journal. It attaches each
row to a CardDAV contact. It never stores contact identity itself: names, phone
numbers and addresses stay in CardDAV, and the module keeps working as plain
contact storage with the module disabled or unreachable.

The public namespace is:

```
/index.php/apps/prm/api/v1/
```

Every route below is relative to that prefix.

---

## 2. Authentication

Every route requires a valid credential, validated against the OpenCloud Graph
endpoint (`<root>/graph/v1.0/me`). Two forms are accepted:

- `Authorization: Basic <user>:<app-token>` (a user plus an OpenCloud app
  password).
- `Authorization: Bearer <access-token>` (an OpenCloud OIDC session token).

An absent or invalid credential answers `401` with
`WWW-Authenticate: Basic realm="ocapps"` (`Bearer` for browsers and bearer tokens) and the error envelope
`{"error":{"code":"unauthorized",...}}`. There are no public or signed routes in
this module: the OPTIONS preflight alone is answered before authentication.

The identity that matters after authentication is the **graph id** (the oc_id
UUID), never the username. Every row is scoped by that id. A username can be
empty; the graph id cannot.

Graph validation is cached (positive 5 min, explicit rejection 30 s) and shared
with the other modules; a credential revocation takes up to 5 minutes to
propagate. That behaviour is `internal/common/auth`, common to the whole
service, and is not re-described here.

---

## 3. Scoping: (user, book, contact)

The unit of identity in this module is the triple **(owner graph id, address
book, vCard UID)**. Two of those three arrive as query parameters:

| Query parameter | Meaning |
|---|---|
| `book` | the CardDAV address book path, e.g. `/remote.php/dav/addressbooks/users/alice/contacts/`. It acts as the vault. |
| `contact` | the vCard UID, e.g. `urn:uuid:...`. |

They travel as query parameters and not path segments because both are arbitrary
strings: an address book path and a UID contain slashes and colons, which would
turn into routing accidents in a path. The path carries the collection and the
row id; the query carries the scope.

**The contact is the pair (book, contact), not the UID alone.** A UID is unique
only inside its address book. The same UID in two books is two different rows,
and a row whose contact was deleted in CardDAV becomes an orphan that is
reported rather than silently dropped (see the orphan endpoints). The
`contacts/move` endpoint exists precisely because of this: when a contact is
moved between books, or recreated under a new UID, its history must be repointed
rather than read as a delete plus an empty new contact.

Routes differ in how much of the triple they need:

- **Per contact** (`book` and `contact` both required): the entity collections
  and the views that answer for one contact.
- **Per address book** (`book` only): the views and narrative collections that
  answer for the whole vault.
- **Per user** (neither): settings, which belong to the person and not to a
  vault.
- **No scope** (authentication only): the catalogues, whose answer depends only
  on the build.

A missing `book` or `contact` on a route that needs it answers `400` with
`{"error":{"code":"invalid_scope",...}}`.

---

## 4. Money

**Amounts are integer minor units, and they are never converted or added across
currencies. This is the single most surprising thing in the schema, so it is
stated first.**

- A `gift.amount` and a `debt.amount` are integer minor units (cents), never a
  float. Money in a float is how a settled balance reads as 0.009999.
- A `currency` is an ISO 4217 three-letter code, upper-cased on write. Only the
  shape is validated (three letters), not membership of the official list: the
  module never converts between currencies, so an unrecognised code costs
  nothing beyond its own display.
- A `gift.amount` may be absent (`null`): "I do not know what it cost" is a real
  answer. When it is absent, `currency` is empty. A `gift.amount` is never
  negative.
- A `debt.amount` is always present and strictly positive. The direction
  (`they_owe` or `i_owe`) carries the sign; a negative amount is rejected.
- There is no grand total anywhere. `debts/balances` returns one entry per
  currency and does not sum across them, because the module has no exchange
  rates and a total that mixed euros with pounds would be a number that looks
  authoritative and is wrong.

---

## 5. Writes answer with the stored row

Every create (`POST`) answers `201` with the **stored row**, and every update
(`PUT`) answers `200` with the **stored row**. The row is re-read from the
database after the write, so the answer is what actually persists, including
server-assigned fields (`id`, `created_at`, `updated_at`, and normalised values
such as a lower-cased `kind` or an upper-cased `currency`).

JSON decoding is tolerant: unknown fields in a request body are accepted and
dropped, not rejected. The consequence that matters for clients is that the
stored row is the way to detect a server that is too old to know a field. A
client sends the field; if the server does not know it, the answer comes back
without it, and the client can tell. This is deliberate (the question was closed
as not planned on exactly this reasoning, and revisited once more in #170), and
it is why the reference below lists the full response shape of each entity:
those fields are the contract.

The other half of that bargain is that **a write accepts the record it answered
with**. A client may send back the entity it was just given, server-assigned
fields and all, and get the same result as if it had sent only the writable
ones. That is what makes the tolerant decoder safe to rely on instead of merely
convenient, and it is enforced rather than promised: every model field is either
accepted by its input or declared server-owned, checked across all twelve
collections by `TestInputModelContract`. A field added to a response without a
way to send it back fails the build, which is how `completed_at` on tasks
slipped through for months (#168) before the check existed.

A delete is the exception to "answer with a row": collection deletes and the
journal delete answer `204` with no body, and the life-events delete answers
`200` with the list of participants it removed (see the life-events section for
why).

---

## 6. Status codes and the error envelope

Errors answer with a JSON envelope:

```json
{"error":{"code":"...","message":"..."}}
```

The codes this module produces:

| Status | `code` | When |
|---|---|---|
| `400` | `invalid_scope` | a required `book` or `contact` query parameter is missing |
| `400` | `invalid_id` | a row id is not a positive integer |
| `400` | `invalid_body` | the body is not valid JSON |
| `400` | `invalid` | the store refused the input (unknown kind, impossible date, missing title, ...). The `message` carries the reason. |
| `400` | `invalid_window` | `until` is earlier than `from` on `reminders/upcoming` |
| `400` | `invalid_cursor` | a partial timeline cursor (not all three parts present) |
| `401` | `unauthorized` | missing or invalid credentials |
| `404` | `not_found` | no row with that id for this owner |
| `413` | `body_too_large` | the request body exceeds the cap |
| `500` | `internal` | an unexpected error; the internal message is logged, not leaked |

### Body cap

Request bodies are capped at `httpx.MaxBodyBytes = 4 << 20`, which is **4,194,304
bytes** (4 MiB). A body over the cap answers `413` with code `body_too_large`.
Before this distinction existed, an oversized body was truncated mid-string and
reported as `400` "malformed JSON body", sending the caller looking for a syntax
error it had not made; the two are now told apart. A genuinely malformed body is
still `400` with code `invalid_body`.

### 404 and a dead network are the same to a client

When the module is not there, its routes answer `404`; when the network is down,
there is no answer at all. A client is not expected to tell those apart, and it
must not try. The `changes/latest` endpoint exists as the probe: a client asks
for it, and if it does not get a `200`, it falls back to plain CardDAV instead
of showing an error. Whether the `404` came from a module that is not deployed
or the silence came from a dead network makes no difference to that fallback.

There is one answer a client can tell apart, and it is the other case: an
**enabled** module whose startup failed serves `503` in its whole namespace
(`{"error":"module prm unavailable"}`), produced by the process wiring rather
than by this module. A `404` means "not deployed or disabled"; a `503` means
"installed but broken". Both mean "use CardDAV".

---

## 7. Entity collections (per contact)

Nine collections follow one shape. For each, `book` and `contact` query
parameters are required.

| Method | Path | Answer |
|---|---|---|
| `GET` | `/notes` | `200`, array of `Note`, pinned first then newest |
| `POST` | `/notes` | `201`, the stored `Note` |
| `PUT` | `/notes/{id}` | `200`, the stored `Note` |
| `DELETE` | `/notes/{id}` | `204` |

The same four routes exist for `dates`, `reminders`, `activities`, `tasks`,
`relationships`, `gifts`, `debts` and `pets`. Updates replace the writable
fields wholesale; there is no PATCH. Deletes are `204`, with no body. A second
delete of the same id answers `404`.

Collection | Writable input fields
|---|---|
| `notes` | `title`, `body`, `emotion`, `pinned` |
| `dates` | `label`, `kind`, `year`, `month`, `day` |
| `reminders` | `label`, `frequency`, `recur_every`, `year`, `month`, `day`, `date_id` |
| `activities` | `kind`, `summary`, `description`, `happened_at`, `participants` |
| `tasks` | `title`, `description`, `due_at`, `completed`, `completed_at` |
| `relationships` | `other`, `other_name`, `type`, `note`, `perspective` |
| `gifts` | `name`, `occasion`, `status`, `amount`, `currency`, `note` |
| `debts` | `direction`, `amount`, `currency`, `reason`, `status` |
| `pets` | `name`, `species`, `breed`, `born`, `died`, `note` |

The enumerated fields (`kind`, `frequency`, `status`, `direction`, `species`,
`type`, and a journal's `mood`) are validated against a fixed vocabulary and
rejected with `400` `invalid` when unknown. The valid values are listed per
entity in the response reference (§10) and served by the catalogue endpoints
(§8). An unknown value is refused rather than stored, so a client cannot
invent vocabulary no other client can label; the built-in catalogues live in Go
and adding one needs no migration.

### Collection ordering and what is NOT there

The nine collections return their **entire** list for the contact. There is no
pagination, no filtering and no sorting parameter on any of them; the ordering
is fixed (notes pinned first then newest, dates in calendar order, reminders
soonest first, activities newest first, tasks open first, gifts ideas first,
debts open first, pets living first). If a contact grows past a comfortable
list, there is no mechanism in the contract to page it. The read-only views that
do page (timeline, journal, changes) are the exception, and their limits are
documented there.

### Notable per-entity behaviour

- **notes**: a note with no `title` and no `body` is refused (`400`).
- **dates**: `year` may be `null` ("unknown year"). `kind` defaults to `custom`,
  month and day are required and validated against the calendar. Reminders
  anchored on a date via `date_id` are realigned when the date is edited.
- **reminders**: `frequency` defaults to `once`; `recur_every` defaults to 1.
  `next_at` is precomputed and stored (unix seconds, midnight UTC of the day).
  `date_id` anchors the reminder to an important date. A reminder whose
  `date_id` does not resolve for this owner is refused.
- **activities**: `summary` is required. `happened_at` defaults to now. The
  `participants` list names everyone who was there; the filed contact is always
  a participant by schema, so sending it or omitting it comes to the same
  thing, and an update replaces the guest list.
- **tasks**: `title` is required. `completed` is a boolean on input; on read it
  is the `completed_at` timestamp (or `null`). Completion is idempotent.
  `completed_at` is also accepted on input, so a task can be sent back under
  the name it was read with: any non-null value means done, `null` or absent
  means open, and the two names can be used interchangeably. The value is
  ignored, because the server owns the completion clock. Sending neither
  reopens a completed task, as a full replacement should.
- **relationships**: exactly one of `other` (a UID in the same book) and
  `other_name` (a free-text name) is expected. Both books must be the same: a
  vault is a closed world. `perspective` says which end the client is editing
  from, so `type` is interpreted from that end. On update only `type` and
  `note` are persisted: an `other`/`other_name` sent on update is ignored,
  because the other end is identity and not a field. The unique index is
  `(user, book, contact, other_contact, type)`, so changing `other` would be a
  different row and not an edit of this one; delete and create instead. A client
  that sends it anyway still gets `200` with the stored row, which names the
  original end, so the no-op is visible rather than silent.
- **gifts** and **debts**: see the money model (§4). `gift.status` defaults to
  `idea`; `debt.status` defaults to `outstanding`, `debt.direction` has no
  default and must be stated.
- **pets**: `species` is a slug from the served catalogue; `born` and `died` are
  optional civil dates.

### Dismissing a reminder

| Method | Path | Answer |
|---|---|---|
| `POST` | `/reminders/{id}/dismiss` | `200`, the stored `Reminder` |

It is a POST and not a PUT because it is not idempotent: dismissing twice
advances a recurring reminder two cycles. A one-off reminder ends with
`next_at` null; a recurring one is rescheduled strictly past today.

---

## 8. Catalogues (no scope)

Three endpoints serve build-time catalogues. They need authentication but no
scope, and their answer depends only on the build, so a client may cache them.

| Method | Path | Answer |
|---|---|---|
| `GET` | `/relationship-types` | `200`, array of `{slug, inverse, group}` |
| `GET` | `/life-event-types` | `200`, array of `{slug, group}` |
| `GET` | `/pet-species` | `200`, array of `{slug}` |

`relationship-types` serves the slug each type inverts to, so the server and the
client cannot disagree about what a type reads as from the other end. These are
closed lists by design; `other` exists as the escape hatch for pets and life
events, and user-defined relationship types are not supported.

---

## 9. Address book views (per book)

These answer for a whole vault and need only `book`. `contact`, where it is
accepted, is a filter, not part of the scope.

### Life events

| Method | Path | Answer |
|---|---|---|
| `GET` | `/life-events` | `200`, array of `LifeEvent`, optionally filtered by `?contact=` |
| `POST` | `/life-events` | `201`, the stored `LifeEvent` |
| `PUT` | `/life-events/{id}` | `200`, the stored `LifeEvent` |
| `DELETE` | `/life-events/{id}` | `200`, `{"participants":[...]}` |

A life event belongs to the address book, not to a contact, and is shared by
everyone who was at it. Two people who were at the same wedding read the same
row with the same id; an edit from either page edits the wedding. `contact` on
the listing is a filter (the vault timeline asks for no contact at all).

The delete is the one delete in the module that answers `200` with a body: the
event was shared, so this request took it off other people's pages, and the
body says which people. A `204` would make "deleted from everybody"
indistinguishable from "deleted from here".

### Journal

| Method | Path | Answer |
|---|---|---|
| `GET` | `/journal` | `200`, array of `JournalEntry`, newest day first |
| `GET` | `/journal/periods` | `200`, array of `{year, entries}` |
| `POST` | `/journal` | `201`, the stored `JournalEntry` |
| `PUT` | `/journal/{id}` | `200`, the stored `JournalEntry` |
| `DELETE` | `/journal/{id}` | `204` |

A journal entry is about a day, not a person. It mentions the contacts it is
about (UIDs only, because a mention exists to reach a timeline and a name with
no contact sheet has none). The listing accepts optional `contact`, `year`,
`month` (ignored without `year`), `q` (a substring of title or body) and
`limit`/`offset`. `limit` defaults to 100 and caps at 500; there is no total,
because `periods` says where the entries are before any of them is read.

### Other per-book views

| Method | Path | Answer |
|---|---|---|
| `GET` | `/reminders/upcoming` | `200`, array of `Reminder` due in a window |
| `GET` | `/tasks/open` | `200`, array of `Task` not yet completed |
| `GET` | `/summary` | `200`, `BookSummary` keyed by contact UID |
| `GET` | `/contacts` | `200`, `{"contacts":[...]}` |
| `GET` | `/changes` | `200`, `ChangePage` |
| `GET` | `/changes/latest` | `200`, `{"seq":N,"next":N}` |
| `POST` | `/orphans/scan` | `200`, `{"orphans":[...]}` |
| `POST` | `/orphans/purge` | `200`, `{"removed":N}` |

- `reminders/upcoming`: optional `from` and `until` (unix seconds). Without them
  the window is today to thirty days ahead. `until` before `from` is `400`.
  `limit` defaults to 100 and caps at 500.
- `tasks/open`: `limit` defaults to 100 and caps at 500. Tasks with no due date
  come last.
- `summary`: the per-contact digest used to decorate the CardDAV list in one
  round trip. It carries counts and the soonest upcoming reminder and the last
  activity, but not the contact's name (that lives in the vCard).
- `contacts`: every UID with some PRM state in the book.
- `changes` / `changes/latest`: the offline-sync change log, see §11.
- `orphans/scan` and `orphans/purge`: orphan maintenance, see §12.

### Per-contact views (both `book` and `contact`)

| Method | Path | Answer |
|---|---|---|
| `GET` | `/timeline` | `200`, `TimelinePage` |
| `GET` | `/relationships/graph` | `200`, `Graph` |
| `GET` | `/debts/balances` | `200`, array of `DebtBalance`, one per currency |

- `timeline`: the merged history of a contact (notes, activities, completed
  tasks, life events, journal mentions), newest first. Keyset-paginated with
  `cursor_at`, `cursor_kind` and `cursor_id` passed back verbatim from the
  previous page; all three must travel together or the request is `400`.
  `limit` defaults to 50 and caps at 200. `next` is null when the history is
  exhausted.
- `relationships/graph`: the family and romantic neighbourhood of a contact as
  nodes and edges, breadth-first. `depth` defaults to 2 and caps at 4; the node
  cap is 200 and `truncated` reports when it was hit. Work and friendship links
  are left out.
- `debts/balances`: the outstanding totals of a contact, one entry per currency
  (`they_owe`, `i_owe`, and their difference `net`). Never summed across
  currencies, never converted.

---

## 10. Settings (per user)

| Method | Path | Answer |
|---|---|---|
| `GET` | `/settings` | `200`, `{"ntfy_topic":"...","language":"..."}` |
| `PUT` | `/settings` | `200`, the stored settings |

Settings belong to the person, not to a vault: a reminder is delivered to a
phone, and a person has one phone however many address books they keep. Neither
`book` nor `contact` is accepted.

- `ntfy_topic` is the topic reminders are delivered to. It is validated to 1 to
  64 characters of letters, digits, hyphen or underscore (ntfy treats a topic as
  the whole access control, so a long random one is the point). Setting it empty
  clears it, which is how reminder delivery is turned off.
- `language` is one of `auto`, `es` or `en`, and reads as `auto` when never
  chosen. `auto` clears the stored row.

The `PUT` is a full replacement, not a patch: an absent field clears that
setting. A user who has configured nothing gets the zero value (`auto`, empty
topic) and a `200`, not a `404`.

---

## 11. The change log (offline sync)

`GET /changes` and `GET /changes/latest` are how a client that keeps an offline
copy finds out what moved, one request per address book instead of walking every
contact.

- `GET /changes?since=N&limit=N` returns a page of the change log oldest first.
  `since` is the cursor from the previous page; zero on a first sync returns the
  whole current state, because the log carries an entry per existing row and
  there is no separate bootstrap endpoint. `limit` defaults to 500 and caps at
  1000. The answer is `{"changes":[Change],"next":N,"more":bool}`.
- Each `Change` is `{seq, kind, op, id, item}`. `op` is `upsert` or `delete`.
  `item` is the row itself in the same shape the collection endpoints return,
  and is absent for a delete. The `kind` is a stable string
  (`note`, `date`, `reminder`, `activity`, `task`, `relationship`, `gift`,
  `debt`, `pet`, `life_event`, `journal_entry`); an entry whose kind an older
  client does not know is skipped by the client.
- `GET /changes/latest` returns the newest cursor as `{"seq":N,"next":N}` (the
  same value twice, so a client can store either name). It is also the
  deployment probe: see §6.

---

## 12. Orphans and `contacts/move`

The contact lives in CardDAV and can be deleted by any client that knows nothing
about this module. Rows whose contact is gone become orphans. The module does
not read CardDAV itself (it has a Graph token, not the user's CardDAV
credentials), so the authoritative list of living contacts comes from the client.

| Method | Path | Body | Answer |
|---|---|---|---|
| `POST` | `/orphans/scan` | `{"contacts":[...]}` | `200`, `{"orphans":[Orphan]}` |
| `POST` | `/orphans/purge` | `{"contacts":[...]}` | `200`, `{"removed":N}` |
| `POST` | `/contacts/move` | `{"from_book","from_contact","to_book","to_contact"}` | `200`, `{"moved":N}` |

`orphans/scan` reports PRM state whose contact is not in the submitted list. It
changes nothing. An empty list is refused (`400`): it is indistinguishable from
a failed CardDAV read, and answering it would invite a full wipe.

`orphans/purge` deletes the PRM state of the named contacts. The caller names
them explicitly; the server never derives a delete list from a scan it did not
see. An empty list is refused for the same reason. The answer `removed` is a
total row count.

`contacts/move` repoints the history of a contact that changed address book or
was recreated under a new UID. It takes only the authenticated user from the
query; source and destination travel in the body. Within one book both ends of a
relationship and the narrative references follow; across books only the links to
a free-text name travel, and the other end stays behind and surfaces in the
origin book's orphan scan.

---

## 13. Response shapes

The JSON field names below are the wire contract. Timestamps are unix seconds;
dates are civil parts, not instants.

```
Note         { id, book, contact, title, body, emotion?, pinned, created_at, updated_at }
ImportantDate{ id, book, contact, label, kind, year?, month, day, created_at, updated_at }
Reminder     { id, book, contact, label, frequency, recur_every, year?, month, day,
               next_at?, last_fired_at?, date_id?, created_at, updated_at }
Activity     { id, book, contact, kind, summary, description?, happened_at,
               created_at, updated_at, participants[] }
Task         { id, book, contact, title, description?, due_at?, completed_at?,
               created_at, updated_at }
Relationship { id, book, contact, other?, other_name?, type, group, note?, reverse,
               created_at, updated_at }
Gift         { id, book, contact, name, occasion?, status, amount?, currency?,
               note?, created_at, updated_at }
Debt         { id, book, contact, direction, amount, currency, reason?, status,
               settled_at?, created_at, updated_at }
Pet          { id, book, contact, name, species, breed?, born?, died?, note?,
               created_at, updated_at }
```

`kind` of a date: `birthday`, `anniversary`, `deceased`, `custom`.
`kind` of an activity: `call`, `meeting`, `message`, `email`, `letter`, `other`.
`frequency`: `once`, `daily`, `weekly`, `monthly`, `yearly`.
`status` of a gift: `idea`, `given`, `received`.
`direction` of a debt: `they_owe`, `i_owe`; `status`: `outstanding`, `settled`.

```
CivilDate        { year?, month, day }
EventDate        { year, month?, day? }            // life events: year known, month/day may not be
DayDate          { year, month, day }              // journal: a complete day
LifeEvent        { id, book, type, title?, description?, place?, date, participants[], created_at, updated_at }
LifeEventParticipant { contact?, name?, role? }
JournalEntry     { id, book, date, title?, body?, mood?, mentions[], created_at, updated_at }
```

```
TimelinePage { entries[{kind,id,at,title,body?,meta?}], next?{at,kind,id} }
BookSummary  { book, contacts{ "<uid>": ContactSummary } }
ContactSummary { contact, last_activity_at?, next_reminder_at?, open_tasks, notes,
                 activities, relationships, gift_ideas, open_debts, pets,
                 life_events, journal_entries }
Graph        { root, depth, nodes[{contact,name?,depth}], edges[{from,to,type,id}], truncated }
DebtBalance  { currency, they_owe, i_owe, net }
ChangePage   { changes[{seq,kind,op,id,item?}], next, more }
Orphan       { contact, notes, dates, reminders, activities, tasks, relationships,
               gifts, debts, pets, life_events, journal_mentions, activity_guests }
```

`next_at`, `last_fired_at` and `settled_at` are unix seconds and null when the
event has not happened. `year` (and `CivilDate.year`, `EventDate.month`,
`EventDate.day`) is null to mean "unknown", never zero: null and zero mean
different things and are not collapsed.

---

## 14. What this module deliberately does not do

- **No pagination or filtering on the nine collections.** They return the whole
  list for the contact, in a fixed order, with no query parameters.
- **No PATCH.** Updates replace the writable fields wholesale.
- **No conditional requests.** There is no ETag handling, no `If-Match`, no
  optimistic concurrency. The last write wins.
- **No contact creation.** The module cannot create a vCard. A participant or
  relationship without a contact sheet is recorded as a free-text name.
- **No currency conversion or cross-currency totals.** See §4.
- **No user-defined catalogue entries.** Relationship types, life event types
  and pet species are closed lists served by the catalogue endpoints.
- **No exchange of contact identity.** Names and other vCard fields never
  travel in these responses; clients join UIDs against the CardDAV they already
  hold.

---

## 15. Timestamp and date conventions

Timestamps (`created_at`, `updated_at`, `happened_at`, `next_at`,
`last_fired_at`, `due_at`, `completed_at`, `settled_at`) are unix seconds.
Civil dates (`ImportantDate.year/month/day`, `CivilDate`, `EventDate`,
`DayDate`) are calendar parts, never an instant: a birthday has no meaningful
timestamp, and sending one through a timezone is what moves a birthday by a day.
The day a life event or journal entry sorts under is derived from its civil
parts as midnight UTC, and that derived key is never sent to clients; the parts
are the date.
