# Spec: offline sync for a notes app

Status: draft, open for comments.
Owner: the sync team.

## 1. Summary

The notes app works offline. Every change made without a connection is kept on
the device and sent to the server when the device is back online. This spec
describes how changes are recorded, sent, merged and confirmed.

The goals, in order:

1. No change is ever lost.
2. Two devices that saw the same changes show the same notes.
3. Sync is cheap: small payloads, few round trips.

Non-goals:

- Real-time collaboration on the same note (a later spec).
- Syncing attachments larger than 10 MB (they upload separately).

## 2. Terms

| Term | Meaning |
|------|---------|
| Device | One installation of the app. |
| Change | One edit to one note: create, update, move or delete. |
| Outbox | The changes a device hasn't sent yet. |
| Cursor | The position of the last change a device received. |
| Version | A number on each note that grows with every change. |

## 3. Recording changes

Every edit writes a change to the outbox in the same local transaction as the
edit itself. A change has:

- an ID, generated on the device (a random 128-bit value);
- the note's ID;
- the kind of change;
- the note's version that the edit started from;
- the new content, or the fields that changed.

```json
{
  "id": "c0a8012e-7d3f-4b1a-9c55-2f1e0c9b7a10",
  "note": "n-42",
  "kind": "update",
  "base_version": 7,
  "fields": {"title": "Groceries"}
}
```

### 3.1 Coalescing

Changes to the same note that haven't been sent yet are merged into one before
sending:

- two updates become one update with the later value of each field;
- a create followed by updates becomes one create;
- anything followed by a delete becomes the delete (or nothing, for a note
  created and deleted offline).

> Coalescing never crosses a sent change: once a change has left the device,
> later edits start a new change.

### 3.2 Limits

- An outbox holds at most 10 000 changes. Past that, the app asks the user to
  connect before editing more.
- A change is at most 1 MB. Larger notes are split into sections on the
  device; see section 7.

## 4. Sending

The device sends its outbox in batches:

```http
POST /sync/push
Content-Type: application/json

{"device": "d-9", "changes": [ ... ]}
```

The server applies each change in order and answers with one result per change:

| Result | Meaning | Device does |
|--------|---------|-------------|
| `applied` | The change is stored. | Removes it from the outbox. |
| `merged` | A conflict was resolved; the answer has the merged note. | Replaces the local note, removes the change. |
| `rejected` | The change can't apply (the note is gone). | Shows a notice, removes the change. |
| `retry` | A temporary problem. | Keeps it and tries again later. |

### 4.1 Batching

- Batches hold up to 200 changes or 2 MB, whichever comes first.
- The next batch is sent only after the previous one's answer.
- A batch that fails as a whole (network error, 5xx) is sent again unchanged;
  the change IDs make it safe to apply twice.

### 4.2 Back-off

After a failed batch the device waits before trying again:

1. 1 second
2. 5 seconds
3. 30 seconds
4. then every 5 minutes, until a push succeeds

The wait resets when the network comes back or the user pulls to refresh.

## 5. Receiving

The device asks for changes after its cursor:

```http
GET /sync/pull?after=CURSOR&limit=500
```

The answer has the changes in the order the server applied them, and the cursor
of the last one. The device applies them and stores the new cursor in the same
transaction.

### 5.1 Changes the device made itself

The server sends a device's own changes back too, marked with the device ID.
The device skips those whose change ID it has already applied, so the order of
push and pull doesn't matter.

### 5.2 First sync

A new device has no cursor. It downloads a snapshot of all notes first, with the
cursor the snapshot was taken at, then pulls from there.

## 6. Conflicts

A conflict is a change whose base version is older than the note's current
version on the server.

### 6.1 Fields

Notes are merged field by field:

- **title**: the later change wins;
- **body**: merged by section (see 6.2);
- **tags**: the union of both sides, minus tags removed on either side;
- **folder**: the later move wins;
- **pinned**: the later change wins.

"Later" means the change the server received last, not the device's clock:
device clocks can't be trusted.

### 6.2 The body

The body is Markdown, stored as sections. Two changes that touch different
sections both apply. Two changes to the same section:

1. if one side only appended text, both are kept, the server's first;
2. otherwise the server keeps both versions in the section, marked:

```markdown
<<< this device
The text from the change being merged.
=== other device
The text that was already on the server.
>>>
```

and the note shows a banner until the user resolves it.

### 6.3 Deletes

- An update to a deleted note is rejected; the device keeps a copy of the
  content in a "Recovered" folder so nothing is lost.
- A delete of a note that changed since the base version still deletes it, but
  the server keeps the deleted note for 30 days.

## 7. Large notes

Notes over 1 MB are split into sections of at most 256 KB, cut at heading or
paragraph boundaries. Each section syncs as its own change with the note's ID
and a section number.

| Note size | Sections | Typical push |
|----------:|---------:|-------------:|
| 100 KB | 1 | 1 change |
| 1 MB | 4 | 4 changes |
| 5 MB | 20 | 20 changes |

## 8. Security

- Pushes and pulls need the user's session token.
- A device only ever receives notes its user may read.
- Change IDs are random, so they don't reveal how many changes a user makes.
- The outbox is stored in the app's encrypted database.

## 9. Observability

The server records, per push:

- the number of changes and their results;
- the time from the oldest change's creation to its application (offline time);
- conflicts by field.

```text
sync.push changes=37 applied=35 merged=2 offline_seconds=5400
```

Dashboards show the 50th and 99th percentile of offline time and the conflict
rate by field.

## 10. Rollout

1. Ship recording and the outbox behind a setting, without sending.
2. Turn sending on for internal devices.
3. Compare their notes with the server nightly; fix any differences.
4. Turn it on for everyone in steps of 10%, watching the conflict rate.

### 10.1 Rollback

Turning sending off keeps changes in the outbox. Turning it on again sends them;
nothing is lost while it is off.

## 11. Open questions

- [ ] Should tags removed on one side and added on the other stay?
- [ ] Is 30 days long enough to keep deleted notes?
- [x] Do we need device clocks at all? (No: section 6.1.)
- [ ] Should the outbox limit depend on the device's free space?

## 12. Alternatives considered

### 12.1 Operational transforms

Transforms would merge edits inside a section, but need every client to apply
the same transforms in the same order. That is much more work than we need for
notes, which are rarely edited on two devices at once.

### 12.2 Last writer wins for the whole note

Simple, but it loses edits whenever two devices change different parts of a
note offline. We saw this in the old app: it was the most common complaint.

### 12.3 CRDTs

A sequence CRDT for the body would merge without conflicts, but makes the
stored format much larger and harder to read and repair by hand. We may revisit
this for real-time collaboration.

## Appendix A: change kinds

| Kind | Fields | Notes |
|------|--------|-------|
| create | all | base version 0 |
| update | the changed ones | |
| move | folder | |
| delete | none | |

## Appendix B: example session

1. The phone goes offline.
2. The user edits the title of note n-42 and adds a tag.
   - The outbox gets one update (coalesced).
3. On the laptop, the user edits the body of n-42.
   - The laptop is online, so the change applies at once: version 8.
4. The phone comes back online and pushes its update with base version 7.
   - The server merges: title and tag from the phone, body from the laptop.
   - The answer is `merged` with version 9.
5. The laptop pulls and receives version 9.

Both devices now show the same note.

---

*End of spec.*
