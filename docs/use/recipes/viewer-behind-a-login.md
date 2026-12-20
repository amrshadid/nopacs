# Recipe: a viewer behind your own login

<!-- description: Show one NoPACs study in the OHIF viewer to a person who signed in to your platform, without giving the browser a key to the archive. -->

[Documentation index](../../README.md) · [Study links](../study-links.md) · [DICOMweb](../../api/dicomweb.md) · [The security model](../../concepts/security.md)

Your platform has users who sign in. A user should open a study in a viewer, in
the browser, and see **that study only**. NoPACs has no login page and knows
nothing of your users: your platform checks the user, then asks the archive for
a [study link](../study-links.md) and gives it to the viewer.

```mermaid
sequenceDiagram
    participant B as Browser
    participant P as Your platform
    participant A as NoPACs
    B->>P: sign in, open a study
    P->>P: may this user see it?
    P->>A: make a study link (the platform's key)
    A-->>P: the link, shown once
    P-->>B: the viewer's configuration with the link
    B->>A: DICOMweb, this study only
```

The platform's key, which reads the whole tenant, never reaches the browser. The
images go from the archive to the browser, not through your platform.

## What you need

- A server with a TLS address the browser can reach.
- A **reader** key on the tenant, for the platform.
- The OHIF viewer, served by your platform at an address of its own, here
  `https://viewer.example.org`.

## Once, by an administrator

```sh
nopacs setting set study-link.enabled true --tenant lab1
nopacs setting set api.cors-origins https://viewer.example.org
nopacs key create --holder "reading platform" --role reader --tenant lab1 --out platform.key
```

The first line lets keys of the tenant make links. The second lets pages of that
address read answers of the archive in a browser. Put `platform.key` where only
your platform's server can read it.

## Each time a user opens a study

1. **Your platform checks the user**, with its own login and its own rules.
   NoPACs does not check this for you.
2. **It asks for a link**, with a short life:

   ```sh
   curl -sS -X POST https://archive.example.org:8443/nopacs.v1.StudyLinkService/CreateStudyLink \
     -H "Authorization: Bearer $(cat platform.key)" -H "Content-Type: application/json" \
     -d '{"tenant":"lab1","studyUid":"2.25.1234567890","lifetime":"3600s","description":"user 4711"}'
   ```

   Put your own user number in `description`, never a patient's name. It is how
   you later know whom a link was for.
3. **It answers the viewer's `app-config.js`** for this user: the one in
   [Study links](../study-links.md#open-it-in-ohif), with `linkPath` from the
   answer in the three roots. Send it with `Cache-Control: no-store`, and only
   to a signed-in user: whoever can fetch it can read the study.
4. **It sends the browser to**
   `https://viewer.example.org/viewer?StudyInstanceUIDs=2.25.1234567890`.

When the user signs out, or loses the right to the study, revoke the link
(`nopacs study link revoke lab1 <id>`, or `RevokeStudyLink`).

## What can go wrong

| What you see | Why | What to do |
|---|---|---|
| The viewer is empty and the browser's console names CORS | The viewer's address is not in `api.cors-origins`, or is written differently (a port, `http`) | List it exactly as the browser shows it |
| `401` for everything | The link has ended, was revoked, or study links are off | Make a new link: the answer is the same for every reason |
| The study opens but a series is missing | The platform's key is masked and that series was archived as received | That is meant |
| `429` | Too many reads at once on one link | The viewer tries again; the bounds are in [Study links](../study-links.md#limits) |

## Do not do this

- **Do not put a key in the viewer's configuration.** A reader key opens the
  whole tenant to everyone who can read the page's source.
- **Do not let your platform's access log keep the link.** Its path holds the
  token.
- **Do not make one link for all users.** You could not revoke it for one of
  them, and the audit log could not tell them apart.

## What was run, and what was not

`make prove-viewer PROVE_VIEWER_STUDY_LINK=1` opens OHIF 3.13 in headless
Chromium with a link and nothing else: the study is drawn, and a second study of
the tenant, opened in the same viewer, is answered as one the archive does not
hold. `make check-study-link` reads a study through a link with dicomweb-client
and curl, and tries forged, expired and revoked links, other studies and other
origins.

**Not run:** a login. No identity provider and no platform is part of these
checks, so steps 1, 3 and 4 are yours to test. Other viewers were not tried.
