# De-identification by kind of image

<!-- description: For each kind of DICOM object and each transfer syntax: what nopacs de-identifies and checks, what it holds, and what your site must review. -->

[Documentation index](../README.md) · [De-identification](../concepts/deidentification.md) · [Profiles](../use/profiles.md) · [Pixel templates](../use/pixel-templates.md) · [Defacing](../use/defacing.md) · [DICOM Conformance Statement](../../CONFORMANCE.md)

This page says what a **de-identifying receiver** does with each kind of object:
what it cleans and checks, what it holds for a person, and what it cannot see,
so that your site must look. A receiver that archives as received does none of
this.

**A tool finds what it was made to find.** Try your profile on files from each
of your scanners, and look at the result, before you trust it
([a runbook](../operate/runbooks/04-test-a-profile.md)).

## What is checked in every file

1. The profile's rules are applied to every element, also inside sequences.
2. The file that will be archived is read again. If a value the profile removed
   is still somewhere in it, the file is **held** (`residual_value`).
3. A file that cannot be processed, or cannot be checked, is held
   (`deid_failed` with a cause). It is never archived as it is.

The second step searches for values **the original file carried in its
elements**. It does not find:

- a name that stands only in free text or only in the pixels;
- removed numbers and free descriptions: they are not searched for, because
  they occur everywhere by chance.

A [text list](../use/profiles.md#text-lists-names-of-staff-sites-and-departments)
of staff, sites and departments adds the names you know.

## By kind of object

"Checked" means the steps above. The last column names the test files' kind in
`make prove-kinds`, which sends public and built files through the real program
and reads the result with pydicom and dcmtk; "-" means no file of this kind is
in that proof.

| Kind | What happens | Your site reviews | Proof |
|---|---|---|---|
| CT, MR, PET, nuclear medicine | Checked, archived | Faces in head scans ([below](#faces)); screen captures and dose pages saved as CT or MR: their pixel text is not looked for | `ct`, `mr`, `pet`, `pet-text`, `nm` |
| Enhanced (multi-frame) MR | Checked in each frame's groups too | The same | `enhanced-mr` |
| X-ray: CR, DX | Checked, archived. **Text in the pixels is not looked for**, unless the header says Burned In Annotation is YES | A sample from each device, for side markers with names or labels | `cr`, `dx` |
| Mammography, breast tomosynthesis | The same as X-ray | The same | `mg`, `bto`, `bto-large` |
| Ultrasound, angiography, fluoroscopy (US, IVUS, XA, RF) | **Held** as `burned_in_risk`, until a pixel rule of the profile says what to do | The pixel rule: look at what it fills | `us-cine`, `us-burned`, `xa` |
| Endoscopy, photographs, ophthalmology, secondary captures, scanned pictures, other (ES, GM, XC, OP, OPT, SC, OT, PX, IO) | **Held** in the same way | The same | - |
| Whole-slide microscopy: the tissue | Checked, archived | Handwriting or labels inside the tissue image | `wsi`, `wsi-ohif`, `wsi-concat` |
| Whole-slide microscopy: LABEL and OVERVIEW images | **Held** as `burned_in_risk`, also when the header says there is no text | - | `wsi-label` |
| Video (H.264, HEVC, MPEG-2) | **Held** as `pixel_text_unsearched` | - | `video-h264`, `video-hevc` |
| Structured reports | Each content item of a concept PS3.15 Table E.3.4-1 lists is removed, given a dummy, kept or cleaned as the table says, and the value of a removed item that names a person, an organization, a device or a place, or identifies, is searched for in what the file keeps; a removed comment, finding, conclusion or Device Description is not, being descriptive text whose common words would hold files. The basic profile alone keeps a dummy of each listed item and the containers that hold them (the meaning of a container's concept a dummy), and removes every other item. The option needs the basic profile beside it: alone it treats no content item, typed text stays, and the profile says so (`keeps_report_text`). With the Clean Structured Content option an item of a concept the table does not list is treated by its value type: a text cleaned, a name a dummy, a date by the date option, a UID remapped, a container's meaning a dummy. A concept written with a retired code is read as its current one where PS3.16 gives the equivalence: by Annex O, the SNOMED-RT style codes of the table's SNOMED CT concepts under the designators SRT, SNM3 and 99SDM; by Annex D (Table D-1), the retired DICOM codes a concept of the table replaced (111401, 113853, 113922, 121037, 121043, 121060, 121109). A code held in the Long Code Value or URN Code Value element is read too, and NCDR's by its Coding Scheme Version 2.0b, or none. An item known only by such a DICOM code or by NCDR's version takes the stricter of its row and of what an unlisted item is given. Any other retired code stays one the table does not list. A value an item holds beside the one its Value Type declares, every value of the root and a Text Value in no content item are treated by their own kind: with the option a text is cleaned, with the basic profile alone it is removed. In a table's cells (PS3.3 C.18.10) a text (Selector UC Value) is cleaned with the option and emptied without it, a UID remapped, bytes emptied. Referenced Content Item Identifier (0040,DB73) is rewritten when items before its target are removed, and the content item or cell that holds it is removed when its target is gone or it names none (in any other item the identifier alone). Where profiles stack, the strictest layer decides an item. A version whose own rule keeps, or only cleans, the value of an item the table removes or replaces records no method code | Text cleaning takes out the names and identifiers the file holds elsewhere, not every kind of text a person may type (a telephone number, an address) in items of concepts the table does not list. The codes, numbers and attribute tags of a table's cells stay as received. A reference an earlier version left naming another item cannot be repaired by a re-run | `sr`, `sr-rider`, `sr-text`, `sr-parts` |
| PDF and other encapsulated documents | The basic profile replaces the document with a dummy. A profile that keeps it and uses text lists holds a document that cannot be searched (`list_unsearchable`) | Any document you keep | `pdf` |
| Presentation states | Checked; with Clean Graphics a listed name in a text annotation is cut or the file is held | Annotations with names no list holds | `gsps`, `gsps-text` |
| Key object selections | Checked; a very large one can be held (`check_too_many_needles`) | - | `kos`, `kos-manifest` |
| Radiotherapy: structures, plan, dose | Checked. Contours are not changed | **Contours drawn on the face or the skin keep its shape**, also when the images are defaced | `rtstruct`, `rtstruct-bare`, `rtplan`, `rtdose` |
| Segmentations | Checked | A segmentation of the skin or the face | `seg`, `seg-liver` |
| Float and double pixel data (parametric maps) | The header is checked; the pixels are not judged | The pixels | - |

Some files of these kinds are held for a good reason that can surprise: a
removed institution name that is also a common word (`Here`) is found again in
another element, and the file waits for a person.

### When is an image "at risk"?

An image is held as `burned_in_risk` when **one** of these is true and no pixel
rule of the profile matches it:

- Burned In Annotation (0028,0301) is YES;
- it is a secondary capture, or an ultrasound, visible light or ophthalmic image
  by its SOP class;
- its modality is US, IVUS, ES, GM, XC, SC, OT, XA, RF, OP, OPT, SM, PX or IO;
- it is the LABEL or OVERVIEW image of a slide, or Specimen Label in Image is
  YES.

Burned In Annotation NO clears all but the last. The archive then believes the
device. A device that writes NO on pictures with text is found only by looking.

What a pixel rule may do is in [pixel templates](../use/pixel-templates.md).
Its text detector finds likely text, not all text: look at its results too.

## By transfer syntax

Compressed images can carry text beside the picture (comments, application
segments).

| Transfer syntax | What is done with that text |
|---|---|
| Uncompressed, RLE | There is none. An overlay hidden in unused bits is cleared |
| JPEG Baseline, Extended, Lossless; JPEG-LS | Comment and application segments are removed |
| JPEG 2000, HTJ2K | Comment segments are removed. The compressed packet data is not read as text: bytes hidden after a tile's last packet are found only when the file lists its packet lengths |
| JPEG 2000 Part 2, MPEG-2, H.264, HEVC, JPEG XL, Deflated Image Frame | Not searched, so the file is **held** (`pixel_text_unsearched`), unless the profile says `"unsearchedSegments": "UNSEARCHED_SEGMENTS_KEEP"` |
| Deflated Explicit VR Little Endian | **Held** (`check_unreadable`) |
| Unknown or private | **Held** (`unreadable`) |

When a rule fills a part of a lossy image, the image is written uncompressed:
compressing it again would lose more. An image larger than `deid.pixel-limit`
once decoded (1 GiB unless you change it) is held.

`make prove-deid` plants names, dates and numbers in these places and searches
for them in what was archived.

## Faces

A face can be drawn from a head CT or MR even when the header is clean.
[Defacing](../use/defacing.md) removes it. Know its limits before you use it:

- **It is off** until an administrator of the installation turns it on.
- **Only CT and MR of the head.** Not PET, not a photograph, not a
  segmentation, not the contours of a radiotherapy plan.
- **It needs a regular stack** of at least 20 slices. With `required`, a series
  it cannot take is held. With `on`, that series is archived **with its face**,
  and the reason is recorded.
- **It can leave something.** Part of the brow, the rims of the eyes and some
  ear outlines can stay. A series with wrong position values, with slices out
  of place, or with a face wrapped to the other side of the picture can keep
  part of the face.
- **It is made for adult heads**, and was measured on public series, not on your
  scanners. A child's head may be turned down, or defaced less than fully.
  Cropped heads, MP2RAGE images and heads already defaced may be turned down
  too.

So: **check a sample from each scanner and each head protocol before you trust
it.** Draw the surface of the archived series in a viewer and look. Do it again
after a software update of the scanner. The check that measures defacing on
public head scans is `make check-deface`.

## Where each limit is explained

[De-identification](../concepts/deidentification.md) for the rules of the
receiver, [profiles](../use/profiles.md) for what a profile can say,
[the reasons a file is held](../use/receiving.md#what-a-person-can-do-about-it),
and the [Conformance Statement](../../CONFORMANCE.md) for the profile options
claimed.

nopacs makes no legal claim about what comes out. Whether data may be shared is
your site's decision.
