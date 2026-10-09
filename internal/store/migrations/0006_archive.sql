-- One random id per archive. The vector addon keys its Postgres rows by it,
-- so archives sharing a database never mix their chunk ids.
CREATE TABLE archive (
	id TEXT NOT NULL PRIMARY KEY
) STRICT;
INSERT INTO archive (id) VALUES (lower(hex(randomblob(16))));
