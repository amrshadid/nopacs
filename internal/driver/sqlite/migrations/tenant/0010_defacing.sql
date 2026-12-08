-- What defacing did to a series (the face and ears removed from a head MR or CT volume at
-- reception), kept by Series Instance UID beside the catalog as a series' sealed device is, so a
-- correction that hides the series keeps its row and an undo finds it: whether it was defaced, the
-- fixed reason it was not, the method and its version as the series' files record them, the fit's
-- measures (the head outlines' overlap, the share of the template's face in view, the voxels set to
-- the background), and when it was written. A later part of the series defaced again replaces it.
CREATE TABLE series_defacing (
    series_uid     TEXT    NOT NULL PRIMARY KEY,
    defaced        INTEGER NOT NULL CHECK (defaced IN (0, 1)),
    reason         TEXT    NOT NULL,
    method         TEXT    NOT NULL CHECK (length(method) BETWEEN 1 AND 64),
    head_overlap   REAL    NOT NULL CHECK (head_overlap >= 0 AND head_overlap <= 1),
    mask_in_view   REAL    NOT NULL CHECK (mask_in_view >= 0 AND mask_in_view <= 1),
    voxels_changed INTEGER NOT NULL CHECK (voxels_changed >= 0),
    made           INTEGER NOT NULL,
    CHECK ((defaced = 1) = (reason = ''))
) STRICT, WITHOUT ROWID;
