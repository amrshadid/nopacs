-- What defacing did to a series (the face and ears removed from a head MR or CT volume at
-- reception), kept by Series Instance UID beside the catalog as a series' sealed device is, so a
-- correction that hides the series keeps its row and an undo finds it: whether it was defaced, the
-- fixed reason it was not, the method and its version as the series' files record them, the fit's
-- measures (the head outlines' overlap, the share of the template's face in view, the voxels set to
-- the background), and when it was written. A later part of the series defaced again replaces it.
CREATE TABLE series_defacing (
    series_uid     text             COLLATE "C" NOT NULL,
    defaced        boolean          NOT NULL,
    reason         text             COLLATE "C" NOT NULL,
    method         text             COLLATE "C" NOT NULL,
    head_overlap   double precision NOT NULL,
    mask_in_view   double precision NOT NULL,
    voxels_changed bigint           NOT NULL,
    made           timestamptz      NOT NULL,
    CONSTRAINT series_defacing_pkey PRIMARY KEY (series_uid),
    CONSTRAINT series_defacing_method_check CHECK (length(method) BETWEEN 1 AND 64),
    CONSTRAINT series_defacing_overlap_check CHECK (head_overlap >= 0 AND head_overlap <= 1 AND mask_in_view >= 0 AND mask_in_view <= 1),
    CONSTRAINT series_defacing_voxels_check CHECK (voxels_changed >= 0),
    CONSTRAINT series_defacing_reason_check CHECK (defaced = (reason = ''))
);
