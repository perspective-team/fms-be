-- Master data admin (Task 13). Old text: M:master/master.repository.ts; only the placeholders change.

-- name: MasterAdminDelayCodes :many
-- delayCodes (master.repository.ts:19)
SELECT code, category, name FROM delay_code ORDER BY code;

-- name: MasterAdminOperators :many
-- operators (master.repository.ts:24): active operators, no sim_profile and no PIN.
SELECT id, full_name AS name, crew, role, title, photo_updated_at
FROM operator WHERE is_active ORDER BY id;

-- name: MasterAdminUnitsDetail :many
-- unitsDetail (master.repository.ts:42)
SELECT u.id, u.class AS cls, u.model_id, u.year, u.hm_start, u.haul_group, u.devices, fa.fleet_id, u.is_active, u.updated_at
FROM unit u LEFT JOIN fleet_assignment fa ON fa.unit_id = u.id AND fa.ended_at IS NULL ORDER BY u.id;

-- name: MasterAdminOperatorsDetail :many
-- operatorsDetail (master.repository.ts:62): inactive operators too, no sim_profile and no PIN.
SELECT id, full_name AS name, employee_no, crew, role, title, simper, is_active, updated_at
FROM operator ORDER BY crew, id;

-- name: MasterAdminEquipmentModels :many
-- equipmentModels (master.repository.ts:81)
SELECT id, class AS cls, brand, model FROM equipment_model ORDER BY class, id;

-- name: MasterAdminDelayCodesDetail :many
-- delayCodesDetail (master.repository.ts:86)
SELECT code, category, name, pinned, is_active FROM delay_code ORDER BY code;

-- name: MasterAdminQuickMessages :many
-- quickMessages(sql, false) (master.repository.ts:94)
SELECT code, kind, text, sort, is_active FROM quick_message ORDER BY kind, sort, code;

-- name: MasterAdminRoadsDetail :many
-- roadsDetail (master.repository.ts:236)
SELECT id, road_code, road_name, kind, length_m, speed_limit_kmh, width_m, grade_pct FROM road_segment ORDER BY id;

-- name: MasterAdminGeofencesDetail :many
-- geofencesDetail (master.repository.ts:255)
SELECT id, name, type, speed_limit_kmh, material_code, loader_unit_id, is_active, updated_at FROM geofence ORDER BY type, id;

-- name: MasterAdminModelClass :one
-- modelClass (master.repository.ts:104)
SELECT class FROM equipment_model WHERE id = $1;

-- name: MasterAdminUnitExists :one
SELECT EXISTS (SELECT 1 FROM unit WHERE id = $1);

-- name: MasterAdminOperatorExists :one
SELECT EXISTS (SELECT 1 FROM operator WHERE id = $1);

-- name: MasterAdminDelayCodeExists :one
SELECT EXISTS (SELECT 1 FROM delay_code WHERE code = $1);

-- name: MasterAdminQuickMessageExists :one
SELECT EXISTS (SELECT 1 FROM quick_message WHERE code = $1);

-- name: MasterAdminLockUnitVersion :one
-- lockVersion (master.repository.ts:121): the row is locked until the transaction ends.
SELECT updated_at FROM unit WHERE id = $1 FOR UPDATE;

-- name: MasterAdminLockOperatorVersion :one
SELECT updated_at FROM operator WHERE id = $1 FOR UPDATE;

-- name: MasterAdminInsertUnit :exec
-- insertUnit (master.repository.ts:136)
INSERT INTO unit (id, model_id, class, year, hm_start, role, devices, is_active, haul_group)
VALUES (@id, @model_id, @class, @year, @hm_start, @role, @devices, @is_active, sqlc.narg('haul_group'));

-- name: MasterAdminUnitConversation :exec
-- The unit chat conversation (the seed makes one for a unit with a tablet).
INSERT INTO conversation (id, kind, unit_id, title) VALUES (@id, 'unit', @unit_id, @unit_id)
ON CONFLICT (id) DO NOTHING;

-- name: MasterAdminUpdateUnit :one
-- updateUnit (master.repository.ts:151): the devices are merged into the old ones, other keys stay. A haul group that was not sent
-- stays too.
UPDATE unit SET model_id = @model_id, class = @class, year = @year, hm_start = @hm_start,
  devices = devices || @devices::jsonb, is_active = @is_active, updated_at = now(),
  haul_group = CASE WHEN @keep_haul_group::boolean THEN haul_group ELSE sqlc.narg('haul_group')::text END
WHERE id = @id RETURNING id;

-- name: MasterAdminDeleteUnitConversations :exec
DELETE FROM conversation WHERE unit_id = $1;

-- name: MasterAdminDeleteUnitRoster :exec
DELETE FROM unit_roster WHERE unit_id = $1;

-- name: MasterAdminDeleteUnit :one
DELETE FROM unit WHERE id = $1 RETURNING id;

-- name: MasterAdminActiveFleetsOfLoader :many
-- activeFleetsOfLoader (master.repository.ts:174)
SELECT name FROM fleet WHERE loader_unit_id = $1 AND is_active ORDER BY id;

-- name: MasterAdminOpenSessionOfUnit :one
-- openSession (master.repository.ts:181): the open tablet session of the unit.
SELECT unit_id, operator_id FROM operator_session
WHERE unit_id = $1 AND logout_at IS NULL ORDER BY login_at DESC LIMIT 1;

-- name: MasterAdminOpenSessionOfOperator :one
SELECT unit_id, operator_id FROM operator_session
WHERE operator_id = $1 AND logout_at IS NULL ORDER BY login_at DESC LIMIT 1;

-- name: MasterAdminInsertOperator :exec
-- insertOperator (master.repository.ts:203)
INSERT INTO operator (id, full_name, employee_no, crew, role, title, simper, pin_hash, is_active)
VALUES (@id, @full_name, @employee_no, @crew, @role, @title, @simper, @pin_hash, @is_active);

-- name: MasterAdminUpdateOperator :one
-- updateOperator (master.repository.ts:211): a NULL pin_hash keeps the old PIN; sim_profile is never touched.
UPDATE operator SET full_name = @full_name, employee_no = @employee_no, crew = @crew,
  role = @role, title = @title, simper = @simper,
  pin_hash = COALESCE(sqlc.narg('pin_hash')::text, pin_hash), is_active = @is_active, updated_at = now()
WHERE id = @id RETURNING id;

-- name: MasterAdminDeleteOperator :one
DELETE FROM operator WHERE id = $1 RETURNING id;

-- name: MasterAdminInsertDelayCode :exec
INSERT INTO delay_code (code, category, name, pinned, is_active) VALUES ($1, $2, $3, $4, $5);

-- name: MasterAdminUpdateDelayCode :one
UPDATE delay_code SET category = $2, name = $3, pinned = $4, is_active = $5 WHERE code = $1 RETURNING code;

-- name: MasterAdminDeleteDelayCode :one
DELETE FROM delay_code WHERE code = $1 RETURNING code;

-- name: MasterAdminInsertQuickMessage :exec
INSERT INTO quick_message (code, kind, text, sort, is_active) VALUES ($1, $2, $3, $4, $5);

-- name: MasterAdminUpdateQuickMessage :one
UPDATE quick_message SET kind = $2, text = $3, sort = $4, is_active = $5 WHERE code = $1 RETURNING code;

-- name: MasterAdminDeleteQuickMessage :one
DELETE FROM quick_message WHERE code = $1 RETURNING code;

-- name: MasterAdminAudit :exec
-- audit (master.repository.ts:226)
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (@actor, @action, @entity, @entity_id, @data);
