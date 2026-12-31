-- The bucket the server writes the installation's backups to, when they go to
-- a bucket and not to a directory. There is one row at most, whose name is
-- what its secret is bound to. secret is the secret access key sealed with the
-- installation key; it is never answered. It holds what the SQLite table
-- holds, in Postgres types.
CREATE TABLE backup_bucket (
    name          text        COLLATE "C" NOT NULL,
    endpoint      text        NOT NULL,
    region        text        NOT NULL,
    bucket        text        NOT NULL,
    prefix        text        NOT NULL,
    path_style    boolean     NOT NULL,
    access_key_id text        NOT NULL,
    secret        bytea       NOT NULL,
    created       timestamptz NOT NULL,
    updated       timestamptz NOT NULL,
    CONSTRAINT backup_bucket_pkey PRIMARY KEY (name),
    CONSTRAINT backup_bucket_name_check CHECK (name = 'backup')
);
