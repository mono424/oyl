-- Migration: unified_documents
-- A synced paper is every kind of document now (docs/documents.md): engine
-- `markdown` beside typst and latex, `kind` for the view (homework or not)
-- and `source`, the material it was started from. Deleting that material
-- unlinks it. Written by hand: three fields and the material_deleted event.
-- Created: 2026-12-05T18:00:00+00:00

-- Modified
DEFINE FIELD OVERWRITE engine ON paper_sync TYPE string ASSERT $value INSIDE ['typst', 'latex', 'markdown'] PERMISSIONS FULL;
DEFINE EVENT OVERWRITE material_deleted ON material WHEN $event = 'DELETE' THEN { UPDATE homework SET sheet = NONE WHERE sheet = $before.id; UPDATE paper SET material = NONE WHERE material = $before.id; UPDATE document SET source = NONE WHERE source = $before.id; UPDATE paper_sync SET source = NONE WHERE source = $before.id; DELETE chunk WHERE material = $before.id; DELETE asset WHERE material = $before.id; DELETE source_part WHERE material = $before.id; };

-- Added
DEFINE FIELD OVERWRITE kind ON paper_sync TYPE none | string ASSERT $value = NONE OR $value INSIDE ['document', 'homework'] PERMISSIONS FULL;
DEFINE FIELD OVERWRITE source ON paper_sync TYPE none | record<material> PERMISSIONS FULL;
