-- The bucket the server writes the installation's backups to, when they go to
-- a bucket and not to a directory. There is one row at most, whose name is
-- what its secret is bound to. secret is the secret access key sealed with the
-- installation key; it is never answered. Times are INTEGER microseconds since
-- 1970 in UTC, as in every other table.
CREATE TABLE backup_bucket (
    name          TEXT    NOT NULL PRIMARY KEY CHECK (name = 'backup'),
    endpoint      TEXT    NOT NULL,
    region        TEXT    NOT NULL,
    bucket        TEXT    NOT NULL,
    prefix        TEXT    NOT NULL,
    path_style    INTEGER NOT NULL CHECK (path_style IN (0, 1)),
    access_key_id TEXT    NOT NULL,
    secret        BLOB    NOT NULL,
    created       INTEGER NOT NULL,
    updated       INTEGER NOT NULL
) STRICT;
