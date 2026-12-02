# Design for user-supplied source images

Status: **implemented**. The design below was built as kernel `image.filter.v2`, including `POST /api/sessions/{code}/image`, session-scoped storage, inline halo tiles, verification, UI, and tests. `image.filter.v1` remains unchanged for generated sources.

## Why

The original batch-image workload generated its source pixels locally from a seed
(`gradient`, `checker`, `noise`). Host uploads let users filter their own pictures
and preserve the following properties:

- no participant files or personal data are read;
- the coordinator can independently recheck every accepted tile;
- workers never need to trust each other;
- the transport stays within its message-size limits.

## Goals

1. Host uploads one PNG or JPEG for a session.
2. The job uses the same five filters (`grayscale`, `invert`, `sepia`, `blur`, `edge`).
3. Each worker receives only the pixels it needs (its tile plus halo), never the whole image.
4. The coordinator keeps the decoded source so `sampled` and `full` verification behave exactly as they do now.
5. Old clients and the existing `image.filter.v1` workload keep working.

## Non-goals

- No persistent image storage. Sessions are already in-memory and short-lived.
- No SVG, GIF, WebP, or animated input in the first version. Decode server-side from PNG/JPEG only.
- No multi-image galleries or per-task image selection.
- No change to `image.filter.v1` semantics. It stays the generated-source workload.

## Design

### 1. New kernel version

Add `image.filter.v2` with an `upload` source variant. Keep `image.filter.v1`
unchanged; the workload registry already exposes kernel versions, so both can
coexist and older workers simply fail to accept v2 tasks.

Proposed normalized config:

```json
{
  "width": 1024,
  "height": 768,
  "tileSize": 96,
  "filter": "sepia",
  "inputHash": "sha256:...",
  "format": "rgba8"
}
```

`seed` and `source` disappear in v2; the source pixels come from the stored
upload. `width`/`height` may be omitted and derived from the decoded image, but
keeping them explicit lets the existing validation limits apply unchanged.

### 2. Upload endpoint

`POST /api/sessions/{code}/image` with the host token, raw body or multipart.

Coordinator steps:

1. Enforce a body limit (suggested 10 MiB encoded).
2. Sniff the content type; accept only PNG and JPEG. Reject SVG and anything else.
3. Decode with Go's `image/png` and `image/jpeg`, which are already available in
   the standard library; no new dependency is required.
4. Enforce limits before decoding where possible, and after decoding always:
   `width`, `height` 64–4096 and `width*height <= 12_000_000`, matching the
   current batch-image limits.
5. Convert to a canonical top-left origin RGBA buffer. Honour EXIF orientation
   for JPEG input so the job matches what the user sees.
6. Compute `sha256` over the canonical buffer. The hash is the input identity and
   the only thing tasks reference.
7. Store the buffer in the session (in memory). Drop it when the session ends or
   the host leaves.

The response returns `{ inputHash, width, height }`; the UI uses that to launch
the job and to show a preview.

### 3. Tiling and task payloads

`Partition` slices the stored buffer into tiles exactly like today: same grid
math, same `halo = 1`, same `MaxTasks` guard at 4096.

Each task's `Params` grows two fields:

```json
{
  "tileX": 192, "tileY": 96, "tileW": 96, "tileH": 96,
  "halo": 1, "index": 7,
  "pixels": "<base64 of (tileW+2*halo) x (tileH+2*halo) RGBA>",
  "inputHash": "sha256:..."
}
```

Why inline pixels: at `tileSize = 512` the halo slice is `514 x 514 x 4`
bytes, about 1.06 MB raw and roughly 1.4 MB as base64, which fits under the
transport's 4 MiB read limit. Inline tiles keep the worker simple, avoid a second
authenticated fetch path, and let each task stand alone for retries and
reassignment.

Guardrail to add: reject a tile whose encoded payload would exceed a fixed
fraction of the transport read limit, with a clear error naming `tileSize`.
If a later release wants larger tiles, switch to a tile-fetch endpoint instead of
raising the message limit.

The `Params` field is already `json.RawMessage`, so this is a workload-level
change, not a protocol-frame change. `TaskAssignPayload` itself is untouched.

### 4. Worker kernel

Mirror of the existing `web/src/workloads/kernels.ts` filter code, with one
difference: `imageSourcePixel` reads from the decoded tile buffer
(`(x - tileX + halo, y - tileY + halo)`) instead of applying a formula. Blur and
edge keep their existing neighbourhood math, so the halo covers them.

Because filters are pure per-pixel or 3x3 operations, the output for a given
tile is identical to the generated-source path.

### 5. Verification

This is the part that must not regress:

- `RenderTile` reads from the stored canonical buffer, offset by the tile origin,
  and recomputes the filtered pixels with the Go kernel.
- `VerifySampled` and full recomputation compare the worker's bytes against that
  recomputation, unchanged.
- `ValidateResult` still enforces exact `tileW*tileH*4` bytes.
- `ValidateAndNormalize` rejects an unknown or missing `inputHash`, so a job can
  never reference an image the coordinator cannot recheck.

Notes:

- The canonicalization step must happen once. If workers decoded the original
  file independently, EXIF handling and colour treatment could diverge and create
  false mismatches. The coordinator decodes and canonicalizes; workers receive
  raw pixels only.
- Store the canonical buffer, not the uploaded file, so verification never
  depends on decoder behaviour at check time.

### 6. Privacy and consent

The current join page says: *"No files or personal data are accessed."* That
statement is true today and must change for v2.

Proposed participant copy, shown only when a session has an uploaded image:

> This session filters a host-supplied image. Your device receives only small
> tile fragments while the job runs, never the full image. Fragments are held in
> memory and discarded when the task ends.

Additional rules:

- The host sees an upload consent line: "This image will be split and sent to
  participants in this session. Do not upload anything you would not share with
  them."
- No persistence: image buffers live only in session memory and are dropped with
  the session, matching the existing `statePersistence: false` behaviour.
- Metadata is stripped by decoding to raw pixels; original files are never
  stored.

### 7. UI

- Add a fourth option to the batch-image source selector: `upload`.
- When selected, show a file picker and a small preview with pixel size and byte
  size. Disable **Launch workload** until the upload finishes and returns a hash.
- Show a clear error for oversized, unsupported, or undecodable files.
- Everything else (scheduler, mode, verification, limits) stays as it is.

### 8. Security checklist

- Server-side decode only; never trust a filename, extension, or client MIME.
- Reject SVG and unknown formats outright.
- Enforce encoded-size and decoded-pixel limits; this covers decompression bombs.
- `image.DecodeConfig` first to check dimensions before allocating.
- Hash-addressed lookup only; no path input from clients.
- Rate-limit uploads per session, or cap to one active input per session.
- Keep the existing rule that only bundled kernels execute; image data is
  parameters, never code.
- Re-run `npm audit` and the auth e2e suite because a new host-token endpoint is
  added.

### 9. Tests to add

Go:

- decode limits: oversize body, oversize dimensions, unsupported format, corrupt file;
- canonicalization: EXIF-rotated JPEG maps to the expected orientation;
- partition: halo slices at image edges and at partial tiles;
- parity: uploaded tile filtered by the Go kernel equals the expected values;
- verification: tampered tile bytes produce mismatches under sampled and full modes;
- lifecycle: hash lookup fails after the session ends.

Web:

- kernel unit tests against known pixel fixtures from the Go side;
- 3x3 filters at tile borders to prove halo correctness;
- e2e: upload → launch → complete → reconstruction matches a solid-colour fixture;
- e2e: launch blocked when the upload fails or is missing.

### 10. Rollout and freeze checklist

Do this after physical-device validation of the current build, not before.

1. Implement behind the new kernel version only; leave `image.filter.v1` untouched.
2. Re-run `scripts/verify.ps1`, `scripts/verify-recovery.ps1`, and `scripts/verify-full.ps1`.
3. Update `docs/protocol.md`, `docs/security.md`, `docs/validation.md`, `README.md`, and the participant consent text.
4. Add the new test count and evidence artifacts to `docs/benchmarks.md`.
5. Bump the app version and state the new capability in release notes.

## Open questions

- 10 MiB encoded limit: comfortable for phone photos, or should it be higher?
- One uploaded image per session, or allow several and let a job pick one?
- Should the completed filtered image be downloadable as a PNG? Today the
  reconstruction is rendered in-browser.
- Do we want a server-side resize step, so huge phone photos are downscaled
  before tiling instead of rejected for exceeding 12 MP?

## Estimated shape of the work

Medium, not small: one new endpoint, one new kernel version, one new import path
on the worker, plus UI, consent, tests, and docs. The scheduling, transport,
lease, and verification machinery already support it without changes, which is
why the design keeps uploads confined to the workload layer.
