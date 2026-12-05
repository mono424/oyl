-- Migration: paper_course
-- A synced paper can be filed under a course on the web (paper_sync.course,
-- set by the API). Deleting the course leaves its papers, no longer filed.
-- Written by hand: the diff is one field and the course_deleted event.
-- Created: 2026-12-05T14:00:00+00:00

-- Modified
DEFINE EVENT OVERWRITE course_deleted ON course WHEN $event = 'DELETE' THEN { DELETE material WHERE course = $before.id; DELETE call WHERE course = $before.id; DELETE fetcher WHERE course = $before.id; DELETE homework WHERE course = $before.id; DELETE document WHERE course = $before.id; DELETE site WHERE course = $before.id; UPDATE paper_sync SET course = NONE WHERE course = $before.id; };

-- Added
DEFINE FIELD OVERWRITE course ON paper_sync TYPE none | record<course> PERMISSIONS FULL;
