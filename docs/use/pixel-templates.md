# Pixel templates: filling burned-in text by device

<!-- description: Fill text burned into pixels by device and image size: make pixel templates, load them from JSON or CSV, test them, and blank archived images. -->

[Documentation index](../README.md) · [De-identification](../concepts/deidentification.md) · [Profiles](profiles.md) · [The command line](command-line.md)

Some scanners draw text into the image itself: a name, an identifier, a date. It
is in the pixels, so no rule about the header removes it. When a device draws it
in the same place on every image of one size, a profile can fill that place
without a person drawing the rectangles into every profile: a **pixel
template** says, for one device and one image size, which rectangles to fill.

A template is for a device and a size:

| Match | How it is compared |
|---|---|
| Manufacturer (0008,0070) | with case folded, and the padding of a DICOM value (spaces, NULs) removed |
| Manufacturer's Model Name (0008,1090) | the same |
| Rows (0028,0010) and Columns (0028,0011) | exactly |
| SOP Class UID (0008,0016) | exactly; empty means any class |

Where a template for the file's SOP class and one for any class both fit, the
one for the class is used. The values are read from the file **as it was
received**, before the profile changes anything, so a profile that removes the
manufacturer still finds its template.

**The server ships no template.** Which rectangles hold text is for a site to
know of its own devices, and a template list taken from another project is not
part of nopacs (a template is only as good as its checking: see
[what is weak](#what-is-weak)). Start from your own devices, add a template, send
a test image of that device, and look at it.

## The profile's side

A pixel rule with the action `redactByTemplate` fills the template's
rectangles in every frame, exactly as `redact` fills its own (an image in a
lossless syntax keeps it and one in a lossy syntax is written uncompressed;
Burned In Annotation is written `NO`, and the Clean Pixel Data code is recorded):

```json
{
  "bases": ["annex-e/basic:2026d"],
  "pixelRules": [{"name": "by-device", "redactByTemplate": {}}]
}
```

The rule takes the same optional `when` conditions as any pixel rule, and, as for
any, the last pixel rule that matches an image decides. A profile that uses it is
of language edition 4, so a server that does not know the action refuses to run
the version rather than archive an image a template should have filled.

An image whose pixels may carry burned-in text (the same test as for the gate in
[de-identification](../concepts/deidentification.md)) that the rule matches and
for which **no template fits** is held in quarantine as `deid_failed`, cause
`no_pixel_template`. It is never archived unfilled. Add the template and release
the file (`nopacs quarantine release`): it is de-identified again and filled. An
image that is not at risk, such as a CT that does not say it carries text, or
the `VOLUME` images of a whole slide (only its label and overview images, or a
slide whose Specimen Label in Image is `YES`, are at risk), is left as it is
when no template fits.

## Loading templates

All changes need the admin role on the tenant and are refused to a masked key;
each is audited with the number of templates (or the key of the one removed),
never an image's value. Listing needs operator.

One template from flags:

```sh
nopacs deid template create lab1 --manufacturer "ACME Imaging" --model "Scan One" \
    --rows 480 --columns 640 \
    --rect 0,0,640,40 --rect 10,10,120,20,from-right,from-bottom
```

A `--rect` is `x,y,width,height` in pixels from the top left corner. After the
four numbers, `from-right` measures x from the right edge and `from-bottom`
measures y from the bottom, so a stamp in a corner stays in it. A template holds 1
to 64 rectangles, each inside the image.

A list from a file, JSON or CSV, at most 1000 templates at a time, all or none:

```sh
nopacs deid template import lab1 templates.json
nopacs deid template import lab1 templates.csv
```

JSON is a list of templates, or an object with the list as `templates`. Fields
the format does not name are refused:

```json
[
  {
    "manufacturer": "ACME Imaging",
    "model": "Scan One",
    "rows": 480,
    "columns": 640,
    "sop_class": "",
    "rectangles": [
      {"x": 0, "y": 0, "width": 640, "height": 40},
      {"x": 10, "y": 10, "width": 120, "height": 20, "from_right": true, "from_bottom": true}
    ]
  }
]
```

CSV has a header line and a line for each rectangle. Lines that follow one another
with the same manufacturer, model, rows, columns, sop_class and station are one
template. `from_right` and `from_bottom` (true or false), and `station`, are
optional columns, in that order; JSON names the station `"station"`:

```csv
manufacturer,model,rows,columns,sop_class,x,y,width,height,from_right,from_bottom
ACME Imaging,Scan One,480,640,,0,0,640,40,,
ACME Imaging,Scan One,480,640,,10,10,120,20,true,true
ACME Imaging,Series Two,512,512,1.2.840.10008.5.1.4.1.1.6.1,0,0,512,30,,
```

The command refuses a file with a ragged line, a field that is not a number where
one belongs, or a header that is not the columns', naming the line and never
quoting it, before anything is sent. The server refuses the whole request, storing
nothing, for a rectangle with a negative position or a side outside 1 to 65535 or
reaching past the image, a SOP class that is not a UID, two templates of one
device, size, SOP class and station (even when their text differs only in case),
and a template the tenant already has (change it with `update`). A tenant holds at
most 10000 templates.

A template may name the one station (Station Name, 0008,1010) it is for, when two
scanners of one model draw their text apart. An image meets the template of its
station before one for any station, and then one of its SOP class before one for
any class: (station, class), (station, any class), (any station, class), (any,
any). Each of those is one template at most, so nothing ties; an image with no
Station Name meets only templates for any station.

`update` changes a template in one step, so the device is never without one while
it changes, as it would be between a `delete` and a `create`, and no image at risk
is held meanwhile:

```sh
nopacs deid template list lab1
nopacs deid template update lab1 --manufacturer "ACME Imaging" --model "Scan One" \
    --rows 480 --columns 640 --station "US-ROOM-3" --rect 0,0,640,48
nopacs deid template delete lab1 --manufacturer "ACME Imaging" --model "Scan One" \
    --rows 480 --columns 640
```

`deid template list` also says where templates are in force: each profile version
a receiver runs (its own, a route's, or the tenant's base profile) that fills by
template. The files held for want of a template are found by their cause and
device, `nopacs quarantine list lab1 --cause no_pixel_template --manufacturer
"ACME Imaging" --model "Scan One"`, and released together once a template covers
them (`quarantine release --all` with the same filters).

A file held because a value of the patient was found in it keeps no device on
its record, so it is not found by the device filters.

The same calls are in the API: `CreatePixelTemplates`, `UpdatePixelTemplate`,
`DeletePixelTemplate` and `ListPixelTemplates` of `DeidService`.

## Checking a template

A template is a claim about where a device draws text, so test it before the
data comes:

1. Add it, and send an image of that device and size through a receiver whose
   profile has the `redactByTemplate` rule (a test tenant, a synthetic or
   public image).
2. Read the archived file with a second tool (pydicom, dcmtk's `dcm2pnm`) and
   look at it: the text is gone, nothing else is.
3. Send an image of the same device in another size: it is held with
   `no_pixel_template`, because a template is exact on size.

## Blanking images already archived

A template added or changed applies to images received afterwards. To blank images
already archived, run `nopacs deid rerun <tenant> [target] --pixels --reason TEXT`,
which needs the admin role and writes a new revision of each image the current
template changes. The re-run blanks each image by the tenant's templates as they
are now, in the image's own transfer syntax: a lossless image stays lossless, and
an image already blank (a lossy one within its coding's noise included) writes
nothing. An image no template fits is listed by instance, as is one in a syntax
with no encoder, which is kept as it is.

A pixel re-run matches each image to a template by the device its series named
when it arrived, kept sealed by the server, so a profile that removes
Manufacturer, Manufacturer's Model Name or Station Name does not stop a template
from reaching it. The kept device is never shown anywhere; the re-run reads it
only to pick a template. A series archived before devices were kept, or brought
back by a rebuild (the files no longer hold what the profile removed), is matched
by its archived header: if its profile removed the maker or model it fits no
template and is listed as `pixels_no_template`, and if it removed Station Name
only a template for any station fits.

## What is weak

- A template is exact on rows and columns. A device that writes the text at
  another position when the image is cropped or zoomed needs a template for each
  size.
- A device whose text moves from image to image (a cursor, a measurement) is not
  covered by a fixed rectangle; use the detector (`detect`) for it, which can miss.
- A template fills what it names. If the text is outside the rectangles, it stays;
  the server cannot tell.
- A server's trial of a profile version (`profile try`, `profile explain`), a
  de-identification job's dry run or check, the copies a forward rule sends and
  the check of an edit read the tenant's templates as a reception does, at each
  file: an image a template covers is cleaned, not held. A trial run in the
  command line's own process (`profile try --local`) has no tenant and so no
  template: it counts an image at risk as held for want of one.
- A profile re-run over the archive applies a newer version's pixel rules, a
  template rule among them, only to images archived as received under a version
  with no pixel rules, never defaced or rewritten since, and whose Manufacturer,
  Manufacturer's Model Name and Station Name the older version kept; it holds the
  others ([profiles](profiles.md), the re-run's list). To apply a template to
  files already archived under a version with a template rule, run a pixel
  re-run (above).

## In the interactive program

`nopacs` (no arguments), then a tenant, then pixel templates (in the De-identify
group; choose it and press enter) has the same steps as the commands, guided:

- `a` adds a template from a sample: a held file, an archived instance or a
  file on the machine. The manufacturer, model, station and size are read from
  the sample, never typed. The rectangles are typed with live checks (inside the
  image, 1 to 64 of them); the screen's actions (tab) add a band across the top
  or bottom and draw a text outline of them.
- The template is previewed before it is saved (`profile try` with the
  template in place of the tenant's, on the sample and on the held files of the
  device), and saved only after the preview. A sample that did not fit is shown
  with the reason, and saving anyway asks first.
- After the save, the screen lists the held files of that device; choose "preview
  releasing them" and press enter (the server counts exactly those, by cause and
  device); it asks for the tenant's name to confirm.
- On a template: `e` changes the rectangles (one update with the etag it
  read) and `d` removes it after saying where it is in force; choose "preview
  on samples" to preview it, "outline" to draw it, and "held files of this
  device" to preview releasing the held files of its device, each with enter.

A file held because a value of the patient was found in it keeps no device on
its record, so the device filter of the quarantine list never finds it.
