# Defacing: removing the face from head scans

<!-- description: Remove the face and ears of head MR and CT series at reception: the deface setting, receiver modes, what is recorded, what is held, and its limits. -->

[Documentation index](../README.md) · [De-identification](../concepts/deidentification.md) · [A reception, end to end](receiving.md) · [Settings](../operate/settings.md)

A head MR or CT holds the shape of a face. Software that renders the skin's
surface from the slices can draw that face well enough to compare it with a
photograph, even when every name and identifier in the header is gone.
**Defacing** fills the face and the ears with the background (no signal on
MR, air on CT) before the series is archived, so the surface drawn from what
the archive holds has no face to compare. The brain is left as it was.

Defacing is off unless it is asked for. It changes the pixels of what is
archived, which a site decides for itself.

## Turning it on

The tenant's setting `deface` says what happens to the head series a tenant
receives. Only an admin of the installation sets it, so a tenant's own admin
cannot lower what the installation asks for:

```sh
nopacs setting set deface required --tenant lab1
```

| Value | What a head series gets |
|---|---|
| `off` (the default) | archived as it came |
| `on` | its face removed; a series that cannot be defaced is archived as it came, with the reason recorded |
| `required` | its face removed; a series that cannot be defaced is held in quarantine as `deface_failed`, never archived with a face |

A receiver may name its own mode in place of the tenant's:

```sh
nopacs receiver update lab1 scanner-1 --deface on
nopacs receiver update lab1 scanner-1 --deface follow   # back to the tenant's setting
```

A route may choose too. An archive rule of a receiver's rule set names a mode
for the studies it chooses, in the rule set file `route create` reads (and
`route export` writes), as `"deface": "DEFACE_MODE_ON"` (or `DEFACE_MODE_OFF`,
`DEFACE_MODE_REQUIRED`; left out, the rule follows):

```json
{"archiveRules": [
  {"name": "heads", "when": "Modality == \"MR\"", "storage": "research", "deface": "DEFACE_MODE_REQUIRED"},
  {"name": "rest", "storage": "main"}
]}
```

The mode of a series is its archive rule's when the rule names one, else its
receiver's when the receiver names one, else the tenant's. A receiver or a rule
set to `off` or `on` on a tenant that requires defacing is a choice only an
admin of the installation may make, and the change is audited; a rule set that
keeps a rule's mode as the version the receiver runs has it is not refused. A
masked key can never change a receiver's or a rule's mode.

The tenant's `required` is a floor. A receiver's or a rule's `off` or `on`
counts below it only when an admin of the installation set that mode: each
receiver and rule remembers whether its mode was set by one, and a change of
the mode by anyone else clears it. So a receiver a tenant's admin set to `off`
while the tenant did not require defacing is defaced as `required` once the
installation requires it, until an admin of the installation sets its mode
again. Setting the tenant's `deface` to `required` answers only the setting;
its audit entry lists, under `deface_gives_way`, the receivers
(`receiver/<name>`) and rules (`rule/<receiver>/<rule>`) whose own mode now
gives way. `route get` shows
each rule's mode in a **DEFACE** column. In the interactive program the
receiver's edit form and the archive rule's form each have a **Deface** field
with the same four choices.

The reception's `archived` step event (`nopacs monitor`) says how many of its
series were defaced: `reception rc-1 of receiver scanner-1 (p1/s1) is
archived, 2 series defaced`.

## What it takes and what it turns down

Only CT and MR image series are looked at: the image storage classes, enhanced
and legacy converted included. Each series is put in slice order and must be
a regular stack: no gap, even spacing, no two slices in one place, and the same
geometry throughout. A CT taken with its gantry tilted is taken by its true
geometry, up to 32 degrees; beyond that, or when Gantry/Detector Tilt
(0018,1120), of the image or of one frame of an enhanced image, and the
slices' positions disagree, it is refused. For an enhanced image's frames that
includes the sign of the tilt, where Patient Position says how the patient lay;
the standard gives the sign no meaning in an ordinary CT image. The frames of an
enhanced image may each have their own rescale. A series that is not a head is left alone and
gets no record: a localizer, a Body Part Examined that names another part of
the body, or a field of view larger than a head and neck.

A single image, fewer than 20 slices, slices too far apart, or a series that
mixes MR and CT is not a volume (`not_a_volume`). It may be only the first
part of a series still coming, so under `required` it is held, with cause
`awaiting_series`, never archived with its face; under `on` and `off` it is
archived as it came.

A head stack is fitted to a template head (the MNI ICBM152 2009c head at 2 mm)
by an affine map that maximizes the mutual information of the two. A mask of
the face and ears drawn on the template is carried onto every slice and filled.
Nothing within 9 mm (MR) or 12 mm (CT) of where the fit places the template's
brain is filled, measured from the nearest edge of each voxel, so a real brain
that lies beyond the template's is left as it was. The head outlines are found
the same way in both heads; for CT, tissue is everything above −500 HU, so the
padding outside a scanner's reconstructed circle is not taken for the head; for
MR it is what stands out from the background, also where the background is noise
as bright as the brain, as in an image made as the ratio of two.

A head turned up to about 45 degrees to a side in the scanner is fitted too.
Because the outline of a head looks nearly the same from any side, the template
is also fitted facing every other way, and what the two heads hold inside is
compared. The fit is refused when any of these holds:

- the outlines of the two heads overlap too little;
- the map scales or stretches the template beyond any adult head, or turns it
  more than 50 degrees;
- fits begun from different starts do not end at the same place, as happens when
  the field of view cuts off much of the head;
- the template does not fit clearly better the way the series' geometry says the
  patient lies than some other way;
- less than three tenths of the template's face is in the field of view, or the
  mask would fall on air or reach into the template's brain.

These checks turn down most heads whose geometry is wrong, not every one
([below](#what-defacing-cannot-promise)). The fit draws nothing at random, and
its arithmetic does not depend on the processor, so the same series gives the
same bytes on every run and on every machine, a run after a crash included.

A series turned down carries one of these reasons, which a held file names as
its `cause`:

| Reason | What it means |
|---|---|
| `missing_geometry`, `mixed_geometry` | a slice has no position or orientation, or the slices disagree |
| `duplicate_position`, `gap`, `uneven_spacing` | the slices do not make one regular stack, or their pictures do not seem to be in the order of their positions |
| `tilt` | the slices are stacked more than 32 degrees off their normal, or the tilt recorded, of the image or of a frame, is not the one their positions show |
| `partial_head` | the field of view is too thin along one direction to hold a head, or holds too little of the face |
| `no_head` | no head stands out from the background |
| `fit_too_poor` | the fitted template does not match the head's outline, fits begun from different starts disagree, or the head does not clearly lie the way its geometry says |
| `mask_outside_head`, `mask_in_brain` | the mask would land on air, or on the brain |
| `unsupported_pixels`, `pixels_unreadable`, `fill_not_representable` | the pixels cannot be read, or the background cannot be written in them |
| `too_large` | the series has more voxels than the engine takes, or does not fit in the server's memory bound for de-identification (`deid.memory`) |
| `unwritable` | the defaced slices cannot be written as files again |
| `contours_reference_defaced` | an RT Structure Set drawn on a defaced series (below) |
| `awaiting_series` | a part of a CT or MR series too short to be a volume yet, held until the rest comes (below) |
| `partly_defaced` | a part held because archiving it would leave its series partly defaced; as a series' record, a series some of whose instances were archived with their face |

## What is recorded

Each defaced file a profile de-identified says so in its record of
de-identification, as the standard asks
([PS3.15 E.1.1](https://dicom.nema.org/medical/dicom/current/output/chtml/part15/chapter_E.html)):

- De-identification Method (0012,0063) gains the method and its version, such
  as `NoPACs 0.2.0 defacing, MNI ICBM152 2009c`.
- De-identification Method Code Sequence (0012,0064) gains code `113102`,
  *Clean Recognizable Visual Features*, from DCM (PS3.16 CID 7050).
- Patient Identity Removed (0012,0062) is left as the profile wrote it:
  defacing alone does not make a file de-identified.

A file archived as received, at a receiver that does not de-identify, gains
neither: those attributes are the record of a de-identification, and a reader
that finds them would take a file that keeps every identifier for a
de-identified one. Its pixels are defaced all the same, and its series'
record (below) says so.

The catalog keeps a record for each series defacing looked at: whether the
face was removed or why not, the method, how many voxels were filled, how well
the head outlines overlapped, and how much of the template's face was in the
field of view. The series' answer in the API carries it as `defacing`;
`nopacs series show` shows it, `nopacs catalog series` adds a `DEFACED`
column when any series has a record, and the program's series page has a
**Defacing** panel. A series with no record was not looked at: defacing was
off, or it is not a head.

A series' record says defaced only while none of its instances is archived
with its face. Under `on`, a part defaced into a series that already holds
instances archived as they came, or a part archived as it came into a series
defaced before, leaves the series recorded as not defaced, with the reason
`partly_defaced`.

The defaced slices of a series received in a lossless transfer syntax, or
uncompressed, are written in the same one. Those of a series received in a
lossy syntax are written uncompressed, since coding them again would lose more,
and take more room once archived.

## Pictures for masked keys

A masked key, the kind given to an AI assistant
([masked keys](mcp.md#what-masking-protects-and-what-it-does-not)), is drawn
no picture of an image that may show a face and whose record holds no code
`113102`: an MR or CT image whose Body Part Examined (0018,0015) names the
head or the neck, or names no part at all, and a rendering of the head saved
with no Modality or as OT or SC. The rule covers the pictures the server
draws (the rendered and thumbnail resources, and so the MCP image tools); a
masked key with a read grant can still retrieve the instance itself. The request is refused 403, naming why
and what changes it, and the refusal is in the audit. A series whose body
part names another part (CHEST, KNEE) is drawn as before, and a key that is
not masked is drawn every picture.

Turning defacing on removes the face from head series as they arrive, and
their pictures are drawn from then on; series archived before keep their
face and stay refused. An administrator of the installation who has decided
a tenant's heads may leave the site with their face, for instance under a
consent that covers it, sets the tenant's switch:

```sh
nopacs setting set deface.masked-pictures true --tenant lab1
```

Neither the tenant's own admin nor a masked key can set it.

## Radiotherapy structures

An RT Structure Set draws its body contour around the skin, face included,
so it would draw again what was filled. Under `required`, one whose contours
reference a series defaced in the same reception, or one the catalog holds as
defaced, is held as `deface_failed` with cause `contours_reference_defaced`.
A structure set archived before its images arrive is not caught: it stays
archived as it came when its series is defaced later.

Radiotherapy planning needs the anatomy near the face. A receiver that takes
planning CTs and their structures should say `--deface off`, set by an admin of
the installation where the tenant requires defacing.

## A series in more than one reception

A series is defaced whole. When a later reception brings more of a series
whose parts its receiver holds as `deface_failed`, those parts are released
into that reception before it is archived (each release audited as
`reception.deface_gathered`), and the parts and the new slices are fitted as
one volume: defaced together, or held again together. A restart in between
changes nothing: the held parts are in the database, and the fit gives the
same bytes. An RT Structure Set held for its contours is not taken this way.

## A held series

A `deface_failed` file keeps its bytes. A release runs it through the same
mode again, together with every other part of its series its receiver holds:
releasing one slice of a held series brings the rest with it. Release it once
something has changed (the server given the memory a `too_large` series
needs, the rest of an `awaiting_series` part sent), or through a receiver
whose mode is `on` (archive it as it came, with the reason) or `off`; under a
tenant that requires defacing such a receiver's mode counts only when an admin
of the installation set it. A file released through another receiver than the
one it came to runs alone, by that receiver's mode.

```sh
nopacs receiver create lab1 heads-as-received --storage main --port 11140 --aet HEADS --any-caller --deface on   # by an admin of the installation
nopacs quarantine release lab1 q_7Zr2 --receiver heads-as-received
```

## What defacing cannot promise

No defacing method makes a head impossible to recognize. This one removes the
face's surface where an affine fit of an adult template places it:

- A child's head, a head far from the template's shape, or a head scanned in an
  unusual position may be refused, or defaced less than fully, and the measures
  in the record are the only sign. Look at a sample of each scanner's series
  before relying on it.
- **A series whose geometry is wrong.** The face is looked for where Image
  Position, Image Orientation and so the patient position put it. A head
  recorded as facing up that faces down, scanned feet first and recorded as head
  first, or with its slices in mirrored order is refused when the engine can
  tell, which on public scans given such a wrong geometry it could; nothing
  proves that it can for every head. One it misses would be recorded as defaced
  with its face left, and with part of its brain filled. Check how a scanner
  records the patient position before relying on defacing.
- **Pictures out of order.** A program that gave a series' pictures to its
  positions in another order (by file name: 1, 10, 11, 2) leaves slices that do
  not follow each other, and the series is refused; on 41 public scans put in
  that order, every one was. A whole block of slices
  moved to the other end of the stack is not always seen, above all on an MR;
  then part of the face may stay and part of the brain be filled.
- **Anatomy folded over the edge of an MR** (wrap-around) is outside the place
  where the face is looked for: a chin or a mouth that appears above the head
  stays there, while the series is recorded as defaced.
- **A head the field of view cuts.** A scan that leaves out the top of the head,
  much of its front or one side gives the fit less to go by. Many such series
  are refused, as `fit_too_poor` or `partial_head`, and one that is taken is
  fitted by what is left of the head. Its record says how much of the template's
  face was in the field of view.
- A series whose face was removed before may be refused as `fit_too_poor`: with
  its front cut away, the head no longer shows which way it faces.
- The uniform image of an MP2RAGE, and any other image in which the brain hardly
  stands out, may be refused as `fit_too_poor`, for the same reason.
- The ears and the back of the head keep their shape where the mask does not
  reach, and the brain's own surface stays as it was.
- The brow and the upper rims of the orbits and the ears next to the brain keep
  some of their shape: the fill stops short of the brain.
- A part that comes after its series was archived is fitted with the other
  held parts of its series, never with the instances already archived. Under
  `required`, a few slices added to a series archived defaced are held
  (`awaiting_series` or `partly_defaced`) until a person decides; under `on`
  they are archived as they came and the series' record turns to
  `partly_defaced`.
- Under `required`, a CT or MR series that is genuinely short (a few slices
  through a head) is held `awaiting_series` until a person rejects it or
  releases it through a receiver an admin of the installation set to `on` or
  `off`.
- A copy of the original kept elsewhere, or sent on before the archive, still
  has its face.

The template's notice is printed with the other third-party notices by
`nopacs-server licenses` and `nopacs licenses`.
