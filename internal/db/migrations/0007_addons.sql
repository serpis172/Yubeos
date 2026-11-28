-- Add-on catalogue cache (Phase 7): one row per configured catalogue, ETag-validated.
CREATE TABLE addon_catalog(
  catalog_id TEXT PRIMARY KEY,
  url TEXT NOT NULL,
  etag TEXT NOT NULL DEFAULT '',
  data TEXT NOT NULL CHECK(json_valid(data)),
  fetched_at INTEGER NOT NULL);
