-- name: TabletUnitClass :one
SELECT class AS cls FROM unit WHERE id = $1;

-- name: TabletP2hTemplatesForClass :many
SELECT t.id, t.doc_no, t.revision, t.title, t.unit_classes, t.notes, t.danger_codes,
       coalesce(jsonb_agg(jsonb_build_object(
         'key', i.item_key, 'sectionCode', i.section_code, 'sectionTitle', i.section_title, 'sort', i.sort,
         'label', i.label, 'pic', i.pic, 'dangerCode', i.danger_code
       ) ORDER BY i.sort, i.item_key) FILTER (WHERE i.item_key IS NOT NULL), '[]')::jsonb AS items
FROM p2h_template t
LEFT JOIN p2h_item i ON i.template_id = t.id
WHERE t.is_active AND sqlc.arg(cls)::text = ANY (t.unit_classes)
GROUP BY t.id
ORDER BY t.sort, t.id;

-- Old text: packages/db/src/repo/p2h.ts p2hTemplateForUnit and p2hTemplatesForClass (tablet state). The casts only
-- name the types for sqlc.
