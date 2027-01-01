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
| `required` | its face removed; a series that cannot be defaced is held in quarantine as `deface_failed`, and so is a [scout image](#scout-images) that may show a face. A series in which [no head is found](#when-the-label-says-another-part) is archived as it came with the reason recorded |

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
enhanced image may each have their own rescale.

### When the label says another part

Body Part Examined (0018,0015) is often wrong, or narrower than the scan, so it
is only a hint: the pixels decide. A CT or MR series labeled as another part,
and any series whose field of view is larger than 450 mm along an axis (a CT for
planning radiotherapy, a whole body), is looked at for a head:

| What is found | What happens |
|---|---|
| a head | it is fitted alone, from at most 300 mm down from its top, and defaced on the full images. If that fails, the series is refused with the reason, as any head is: held under `required` |
| no head | archived as it came under `on` and `required`, recorded `not_a_head` |
| something that may be a head but cannot be told from what lies beside it, as arms against the head in an MR; more than one head; or no head, in a wide view labeled as the head or the neck | refused with `head_not_found_in_view`: held under `required` |

In CT a head is known by the bone that closes around the brain; in MR, and where
that bone is out of view, by its outline: standing free on both sides, longer
from front to back than across, with a top or a neck. It is looked for at the
upper end as the series' geometry says the patient lies, feet first, prone and
on a side included.

**Where the line is.** A view that ends at the shoulders, the neck, the chin or
the mouth holds no head, so an ordinary scan of the chest or the cervical spine
is archived, with the lower part of a face if it shows that. One that reaches
the eyes (130 mm above the narrowest part of the neck, or 24 mm of the closed
skull) holds one. Most of these are then held under `required`, since the fit
needs more of the head than that.

Two things that cannot be told are held as `head_not_found_in_view` only when the
label is `CSPINE`, `SPINE` or `WHOLEBODY`, or the view is wide and not labeled;
with any other label the label is believed, and the series is archived:

- a stack of 100 mm or more that is narrower than the head, so that the head goes
  on beyond it on both sides, and that reaches the eyes above a neck in view. A
  back looks much the same, so the neck must be at most 0.7 as deep as the head
  within 80 mm above it, and **one labeled `SPINE` is archived**;
- a CT whose values are not in Hounsfield units (air stored as 0, no rescale), or
  a series of more than four orientations, each large enough for a head.

These are left by their label alone, recorded `not_a_head` too:

- a knee, ankle, foot, leg, thigh (`LOWER EXTREMITY` too), hand or wrist, which
  cannot show a face;
- **a stack less than about 100 mm thick labeled as another part**, or one of any
  label but the head's in a view over 450 mm. A sagittal MR of the cervical
  spine is one, and its middle slices can show a profile;
- a stack narrower than the head with no neck in view;
- a head in parts, when a part shows too little of it: see
  [a series in more than one reception](#a-series-in-more-than-one-reception);
- a series labeled as a part away from the head (`CHEST`, `ABDOMEN`) whose pixels or
  positions cannot be read. Labeled `CSPINE`, `SPINE` or `WHOLEBODY`, or not
  labeled and wide, it is held with that reason.

**Some parts that are no head are held** under `required` as
`head_not_found_in_view`, since a limit that let them through would let small
heads and thin necks through too: an ankle 88 mm thick or more in a series not
labeled as one, a heart of 130 to 150 mm that alone is bright in an MR
angiography, and a back labeled `CSPINE` or `WHOLEBODY` that gets shallower by a
third within 80 mm. Look at the pictures and release them.

A series of a field of view up to 450 mm labeled as the head or the neck, or
with no part nopacs knows, is taken for a head as it is: **an abdomen with no
label in such a view is still held** as `fit_too_poor`. Two heads in such a view
are not looked for, and one may keep its face. A series that is neither
CT nor MR, such as PET, is not looked at and has no record.

**Radiotherapy planning CT is now defaced, or held, where it holds a head.**
Skin filled with air changes a dose computed on it: see
[radiotherapy structures](#radiotherapy-structures).

### Scout images

A scout (localizer) image, one whose Image Type (0008,0008) holds `LOCALIZER`,
is no part of a volume, so it cannot be defaced; a scout of a head from the side
draws the profile of the face. Scouts are judged apart from the rest of their
series: one whose Body Part Examined names the head or the neck, a part scanned
with the head in view (`CSPINE`, `WHOLEBODY`), or no part nopacs knows (none at
all, a local word), may show a face. One labeled `SPINE` is archived, since most
are of the back: **a scout of the neck labeled so is archived with its profile**,
and [a masked key is refused it](#pictures-for-masked-keys).

| The scout | Under `on` | Under `required` |
|---|---|---|
| may show a face | archived as it came, with the reason recorded | held as `deface_failed`, cause `localizer` |
| names another part of the body | archived as it came, with the reason recorded | the same |

A scout whose modality is not that of the images beside it (a CT scout among MR
slices) makes the series a mixed one, held whole under `required` as
`awaiting_series`.

The other images of the series are judged without it: a head scan that holds its
own scout is defaced and archived, and only the scout is held. A scout does not
have to be a head's to be held: **many scanners name no body part, so under
`required` the scout of an abdomen may be held too.** A scout archived beside a
defaced head leaves the series recorded `partly_defaced`, since not every image
of it is defaced.

If you never need scouts, have the route
[discard them](routing.md) before they are archived; one held already is
rejected, or released with its face by an admin of the installation
([a held series](#a-held-series)).

Only the Image Type tells a scout. An image of another plane or size with no
`LOCALIZER` in it makes the whole series `mixed_geometry`, held under
`required`.

### A series too short

A single image, fewer than 20 slices, slices too far apart, or a series that
mixes MR and CT is not a volume (`not_a_volume`). It may be only the first
part of a series still coming, so under `required` it is held, with cause
`awaiting_series`, never archived with its face; under `on` it is archived as
it came, recorded `not_a_volume`, and under `off` with no record.

### How the face is found

A head stack is fitted to a template head (the MNI ICBM152 2009c head at 2 mm)
by an affine map that maximizes the mutual information of the two. A mask of
the face and ears drawn on the template is carried onto every slice and filled:
everything in front of a plane from just above the eyebrows to under and behind
the angle of the jaw, and the outer ears. That is the eyes, the nose, the front
of the cheeks, the mouth, the jaw back to about its angle, the chin, and below
them the front of the neck with the throat. Left are some tissue on the sides of
the head between the cheek and the ear, and the back of the neck and of the
head.
Nothing within 9 mm (MR) or 12 mm (CT) of where the fit places the template's
brain is filled, measured from the nearest edge of each voxel, so a real brain
that lies beyond the template's is left as it was. For a CT whose slices reach
more than 3 mm along the stack (the distance between slices, or their median
Slice Thickness (0018,0050) when that is more) the distance grows by 0.85 mm for each
millimeter beyond the third (13.7 mm for 5 mm slices): a thick slice blurs the
brain's edge over its whole thickness, so the fit places it less surely. For
slices that reach more than 2.5 mm, the ears are filled 10 mm further on every
side, MR included, since a thick slice is filled only where its center is in the
mask and the rim of an ear just outside it would stay as an outline. The head
outlines are found the same way in both heads; for CT, tissue is everything above −500 HU, so the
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
  mask would fall on air or reach into the template's brain;
- the head's own surface lies off the template's: the face, from the brow to the
  lips, more than 10 mm behind it, the forehead more than 8 mm behind or 13 mm
  ahead of it, or the top of the head more than 12 mm above or below it (each
  the median along lines through the field of view, in the template's size; a
  part that is not in view is not judged);
- the head is smaller than any this was proven on (its fitted volume is under
  0.54 of the template's; the heads measured on public scans were 0.55 to 0.86),
  or the file says that the patient is under 13 years old.

The age is read from Patient's Age (0010,1010) as the file holds it **after**
de-identification. The basic profile of PS3.15 Table E.1-1 removes it, so at a
receiver that de-identifies with such a profile only the size of the head is
left to tell a child, and a head over the limit is defaced whatever its age. An
age written without its leading zeros (`7Y`) counts as well. A missing or
malformed age changes nothing, and no age ever makes a head pass.

Once the face is filled, the **result is looked at** before the series counts as
defaced. It is refused as `face_left` when any of these holds:

- a piece of tissue of more than 320 mm³, cut off from the head, stands at its
  side, as the rim of an ear does, or, on MR, at the far edge of the image, as a
  nose folded over the edge does. Tables, head holders, pillows, and a pad or a
  hand beside the ear are told from these by their place and size;
- the front of the head did not move back enough at the nose (10 mm), the lips
  or the chin (25 mm), for each of them that is in the field of view. One whose
  tissue lies behind the mask did not move.

A head with none of the three in view has nothing of this to judge. It is
accepted, as it was before the result was looked at, when the checks of the fit
pass and three tenths of the template's face are in the field of view.

These checks turn down most heads whose geometry is wrong, not every one
([below](#what-defacing-cannot-promise)). The fit draws nothing at random, and
its arithmetic does not depend on the processor, so the same series gives the
same bytes on every run and on every machine, a run after a crash included.

A series turned down carries one of these reasons, which a held file names as
its `cause`:

| Reason | What it means |
|---|---|
| `localizer` | a scout image that may show the profile of a face ([above](#scout-images)) |
| `missing_geometry`, `mixed_geometry` | a slice has no position or orientation, or the slices disagree |
| `duplicate_position`, `gap`, `uneven_spacing` | the slices do not make one regular stack, or their pictures do not seem to be in the order of their positions |
| `tilt` | the slices are stacked more than 32 degrees off their normal, or the tilt recorded, of the image or of a frame, is not the one their positions show |
| `partial_head` | the field of view is too thin along one direction to hold a head, or holds too little of the face |
| `no_head` | no head stands out from the background |
| `head_not_found_in_view` | the field of view is wide, or the label names another part, and it may hold a head that cannot be told from what lies beside it ([above](#when-the-label-says-another-part)) |
| `fit_too_poor` | the fitted template does not match the head's outline or lies off its surface, fits begun from different starts disagree, or the head does not clearly lie the way its geometry says |
| `outside_proven_size` | the head is smaller than face removal is proven on, or the patient is under 13 by the age in the file |
| `face_left` | the face was filled, and the result still shows part of it or of an ear; nothing of that result is kept |
| `mask_outside_head`, `mask_in_brain` | the mask would land on air, or on the brain |
| `unsupported_pixels`, `pixels_unreadable`, `fill_not_representable` | the pixels cannot be read, or the background cannot be written in them. `pixels_unreadable` is also a series the engine failed on: the server's log then has an error, `defacing panicked`, worth [reporting](https://github.com/amrshadid/nopacs/issues) without the images |
| `too_large` | the series has more voxels than the engine takes, or does not fit in the server's memory bound for de-identification (`deid.memory`) |
| `unwritable` | the defaced slices cannot be written as files again |
| `contours_reference_defaced` | an RT Structure Set drawn on a defaced series (below) |
| `contours_unreadable` | an RT Structure Set whose references to its series cannot be checked (below) |
| `awaiting_series` | a part of a CT or MR series too short to be a volume yet, held until the rest comes (below) |
| `awaiting_referenced_series` | an RT Structure Set whose series is not archived yet, or has images that are still held; the reception that brings the series takes it in and decides it after the series (below) |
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

The catalog keeps a record for every CT and MR image series defacing looked at, those
it left alone included: whether the face was removed or why not, the method, how many voxels were filled, how well
the head outlines overlapped, and how much of the template's face was in the
field of view. The series' answer in the API carries it as `defacing`;
`nopacs series show` shows it, `nopacs catalog series` adds a `DEFACED`
column when any series has a record, and the program's list of series has the
same column and its series page a **Defacing** panel. Only a record that says
defaced says a face was removed; `not_a_head`, `not_a_volume` and `localizer`
say the series was left as it came for what it was judged to be. To a masked key
these three are not shown for a series archived as received, whose headers it
may not read. It reads `outside_proven_size`, which may say that the patient is a
child, and `head_not_found_in_view` as `fit_too_poor`, and is shown no head
overlap with any of the three.

A series whose every defaced file the check after de-identification held has no
record: no image of it was archived.

A CT or MR series with **no record** was archived while defacing was off, or by
an earlier version, which left a series alone without saying so: one judged not
to be a head, or a head series that held a scout image, archived whole with its
face even under `required`. Find them with:

```sh
nopacs catalog series lab1 --no-defacing-record --all
```

It lists the CT and MR series with no record, newest first, and takes
`--modality`, `--receiver`, `--since` and `--until` (`without_defacing_record` in
the API's `ListSeries`). Each may show a face. Two kinds stay in it with
defacing on: a series of other objects than CT and MR images under these
modalities, such as secondary captures, which defacing never looks at, and a
series that held instances with no record before, until a head in it is judged.
To a masked key the list leaves out the series archived as received. A series nothing is added to
stays in the list: defacing works on what arrives, not on what is archived. To
have one judged, [delete it](correcting.md) and send it again from where its
original is kept (what matches a deleted file is held until a person allows it),
or keep it from people who may not see a face.

A series' record says defaced only while none of its instances is archived
with its face. Under `on`, a part defaced into a series that already holds
instances archived as they came, or a part archived as it came into a series
defaced before, leaves the series recorded as not defaced, with the reason
`partly_defaced`. So does a scout archived beside a defaced head.

The defaced slices of a series received in a lossless transfer syntax, or
uncompressed, are written in the same one. Those of a series received in a
lossy syntax are written uncompressed, since coding them again would lose more,
and take more room once archived.

## Pictures for masked keys

A masked key, the kind given to an AI assistant
([masked keys](mcp.md#what-masking-protects-and-what-it-does-not)), is given
neither a picture nor the pixels of an image that may show a face and whose
record holds no code `113102`: an MR or CT image whose Body Part Examined
(0018,0015) names the head or the neck, a part scanned with the head in view
(`CSPINE`, `SPINE`, `WHOLEBODY`), or no part nopacs knows, and a
rendering of the head saved with no Modality or as OT or SC. The rule covers
every route that hands out pixels: the pictures the server draws (the
rendered and thumbnail resources, and so the MCP image tools), and the
instance as stored (a DICOMweb retrieve, its frames and bulk data, a
download, a link, a package, a `ReadFiles` stream). The request is refused
403, naming why and what changes it, and the refusal is in the audit; a
retrieve of several instances leaves the image out and says so, and a
package lists it as left out
([what the assistant is shown](mcp.md#what-the-assistant-is-shown)). A
series whose body part names another part (CHEST, KNEE) is given, unless its
record says a head was found in it that was not defaced, or may be in it; with
no record, as where defacing is off, the label is believed. A key that is not masked is given every image.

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
So is one drawn on a series only partly defaced (`partly_defaced`, or any
voxel changed), such as a head of which one slice was released undefaced and
the rest defaced: its contours still draw the face the other slices lost.
Under `required`, one that arrives before the series it is drawn on is held
with cause `awaiting_referenced_series`. So is one drawn on a series of which
images are held for their defacing, or of which the archive has no image and
only other objects, such as raw data. The reception that brings that series
takes it in and decides it after the series: archived beside a series that is
not a head, held `contours_reference_defaced` beside a defaced one. Rejecting
the held images does not free the contours: with no image left they wait for a
series that will not come, so reject them too, or release them as they came
(`--undefaced`, an admin of the installation). The series
is read from the structure set's references (PS3.3 C.8.8.5), and looked up in
the whole tenant by its Series Instance UID, whatever study the reference
names. A structure set whose references cannot be checked is held with cause
`contours_unreadable`: references that cannot be read, more than 1000 series
referenced, or not one valid UID among them. One held awaiting a series that
then arrives in another study stays held until a person decides: the
reception that brings a series takes in only the structure sets held for
its own study.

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
same bytes. A scout image held as `localizer`, and an RT Structure Set held for
its contours or for references it cannot read, are not taken this way.

That holds for a series taken for a head. One labeled as another part,
`WHOLEBODY` included, does not wait for the rest: most of its short parts are
whole scans that nothing follows, and would be held for good. Each part is judged
by what it shows alone. Under `required`:

- a part in which no head is found is archived, **also when it holds a piece of
  one** too small to be told, as the top 85 mm of a head;
- a part with the head is defaced, or held with its reason;
- a part with no head that comes after one was defaced is held as
  `partly_defaced`, since a series recorded defaced holds no image that was not.

Send such a series whole, in one association or one request.

## A held series

A `deface_failed` file keeps its bytes. A masked key reads the causes `localizer`
and `awaiting_series` as `not_a_volume`, since they tell what the file's headers
say it is. It reads `outside_proven_size`, which may tell a child, and
`head_not_found_in_view`, which tells a wide field of view or a label of another
part, as `fit_too_poor`. Each is found by the cause it reads. The audit entry of
a part taken into a later reception names the cause the same way for everyone,
since an exported audit log cannot be masked afterwards.

A release runs it through the same mode again, together with every other part of its series its receiver holds:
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

An admin of the installation may also release one held file to be archived
with its face, with no other receiver: `--undefaced` with a reason
(`release_undefaced` in the API), kept in the audit entry with the detail
`undefaced=true`. An admin of the tenant alone and a masked key are refused,
each refusal written in the installation's audit log. Only a file held
`deface_failed` at that moment may be released so: one already released
plainly, or one that would land again as a new file instead of joining its
reception, is refused. The same release undefaced asked again (a client
repeating after a lost answer) is answered as it stands, with nothing audited
again. The release names the file by its SOP Instance UID and its checksum,
so another held file with the same UID and other bytes, released plainly, is
still defaced. The series is then recorded `released_undefaced`, or
`partly_defaced`, with the measures of what was defaced, when other instances
were defaced; the other held parts of
the series stay held.

```sh
nopacs quarantine release lab1 q_7Zr2 --undefaced --reason "the study's protocol needs the face"   # by an admin of the installation
```

## What defacing cannot promise

No defacing method makes a head impossible to recognize. This one removes the
face's surface where an affine fit of an adult template places it:

- A child's head, a head far from the template's shape, or a head scanned in an
  unusual position may be refused, or defaced less than fully. An older child's
  head is as large as a small adult's, so only an age in the file tells it.
  Check a sample of each scanner's series before relying on it
  ([below](#checking-a-sample-of-each-scanner)).
- **A series whose geometry is wrong.** The face is looked for where Image
  Position, Image Orientation and so the patient position put it. A head
  recorded as facing up that faces down, scanned feet first and recorded as head
  first, or with its slices in mirrored order is refused when the engine can
  tell, which on public scans given such a wrong geometry it could; nothing
  proves that it can for every head. One it misses would be recorded as defaced
  with its face left, and with part of its brain filled. Check how a scanner
  records the patient position before relying on defacing.
- **The evidence is a sample.** The engine was checked on 30 public series
  (28 defaced) from IXI, CQ500 and OpenNeuro, with a second look at 11 more MR
  and 42 more CT, on one computer. Faces were judged by a stand-in for
  recognition (a face detector on rendered surfaces), not by people or
  photographs. On MR the brain was judged by HD-BET; on CT, which HD-BET does
  not take, by a rougher stand-in mask, so "no brain voxel changed" is weaker
  evidence on CT. The mask keeps 12 mm from the template's brain on thin CT,
  and the most a real brain needed in that sample was 11.0 mm, on one
  pathological scan: a CT whose brain lies farther out could have a brain
  voxel changed. Children's heads were not in the sample.
- **About one good head in twenty is refused.** Of 581 public T1 heads of adults
  (IXI, three scanners), each sent to a receiver with `required`, 552 were defaced
  and 29 refused: 5.0%, and with so many scans the true share lies between 3.5%
  and 7.1%. Seventeen were `fit_too_poor`, one `uneven_spacing` and eleven
  `face_left`. All eleven came from one scanner; in seven of them the tip of the
  nose lay folded at the back edge of the image, in three the rim of an ear
  stayed, and one had its mouth blotted out by an artifact. Plan for a person to look at what is
  held. T2, CT and scans with more of the body in view were not counted this way.
- **Pictures out of order.** A program that gave a series' pictures to its
  positions in another order (by file name: 1, 10, 11, 2) leaves slices that do
  not follow each other, and the series is refused; on 41 public scans put in
  that order, every one was. A block of pictures moved from one end of the
  stack to the other is refused when both ends of the stack show the head: the
  two ends that now meet look alike, and the new ends do not. On 30 public scans
  with a tenth to nine tenths of their pictures moved either way, every one
  was. A shift that moves only slices of air or noise past the end is not
  seen, and need not be: no face is moved. The other way, a sagittal series
  whose field of view cuts both sides of the head starts and ends with the two
  sides of one face; on 12 public heads cut so it was taken, but a head whose
  two sides look nearly the same may be refused as `uneven_spacing`.
- **The look at the result trusts the fit.** It finds an ear's rim, a folded nose
  or a landmark the fill missed around a good fit. A template placed wrong as a
  whole moves the look with it, and only the distance between the two heads'
  surfaces tells. On 13 series of 12 public heads a template moved 10 mm
  forward was always refused, and one moved 20 mm up or down; one 10 mm too
  high or too low was often taken. **A head pitched 15 degrees against the
  template, its chin up or down, is taken**: a beard, a receding chin and a
  heavy jaw look the same to these distances. Nor are a template turned or moved
  to a side looked for. The limits come from these few heads, and a head unlike
  them (a thick bandage, high braids) may be refused.
- **Cheeks and skin left just behind the mask** are not looked for: nothing tells
  them from what a good cut leaves.
- **Anatomy folded over the edge of an MR** (wrap-around). A nose folded to the
  image edge behind the head is refused as `face_left` when it stands apart from
  the head there. It is not looked for where a head is found in a wider view and
  the image's edges are not read with it. One that touches or overlaps the back
  of the head is not seen, nor is a chin or a mouth that appears above the head:
  the series is recorded as defaced with it there.
- **An ear's rim that stays joined** to the scalp, to a head holder or to a pad is
  not told from them.
- **Beside the head** the fill reaches 122 mm from the middle of the head, in the
  template's size, at the height of the ears alone, so that ears standing out are
  filled. A hand or a pad held there loses what lies in that place. An arm, a
  shoulder and anything farther out is left as it was.
- **A head the field of view cuts.** A scan that leaves out the top of the head,
  much of its front or one side gives the fit less to go by. Many such series
  are refused, as `fit_too_poor` or `partial_head`, and one that is taken is
  fitted by what is left of the head. Its record says how much of the template's
  face was in the field of view.
- **A series whose face was removed before**, by another tool, is likely to be
  refused, and held under `required`: as `face_left`, since its front can hardly
  move back again, or as `fit_too_poor`, since the head no longer shows which way
  it faces.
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
  through a head) is held `awaiting_series` until a person rejects it or an
  admin of the installation releases it (`--undefaced`, or through a receiver
  set to `on` or `off`).
- A head series archived defaced and sent again whole is defaced again and
  compared with the defaced copy, so it is the same file, not a different one.
  A few slices of it sent again alone are too short to deface the same way, so
  they are compared with their face and held as a different file until a
  person decides.
- A copy of the original kept elsewhere, or sent on before the archive, still
  has its face.

## Checking a sample of each scanner

The checks above were measured on public scans, not on your scanners. Before a
tenant relies on defacing, take a few series from each scanner and each
protocol (a head MR, a head CT of thin and of thick slices) and send them
through a receiver whose mode is `on`:

1. Read each series' record (`nopacs series show`, or the program's
   **Defacing** panel): it says whether the face was removed, and if not, why.
   A head overlap or a face in view close to its bound says the fit had little
   to go by.
2. Look at the defaced series in a viewer, as a 3D rendering of the skin from
   the front and from each side, and through the slices: no eyes, nose, mouth
   or ears should be recognizable, and no slice should show the brain cut.
3. Compare it with the original the scanner keeps: the brain on each slice
   should be unchanged.
4. Check that the scanner records the patient position (Patient Position
   (0018,5100), Image Orientation (Patient) (0020,0037)) as the patient lay,
   and that its slices' pictures follow their positions: scrolled through,
   the anatomy of the original changes smoothly from slice to slice.

`required` holds only the series the engine refuses; a series it takes and
defaces badly is archived all the same. So for a scanner whose defaced series
fail any of these, defacing cannot be relied on until the cause is known:
deface its heads outside the archive before they are sent, or keep them in a
tenant that is not shared.

The template's notice is printed with the other third-party notices by
`nopacs-server licenses` and `nopacs licenses`.
