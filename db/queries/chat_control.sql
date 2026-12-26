-- name: ChatConversationList :many
-- Old text: M:chat/chat.repository.ts listConversations (:38). Broadcast channels first, then the latest message.
-- The old text joined the last message with `LEFT JOIN LATERAL (...) lm ON true`; sqlc types the columns of a lateral
-- sub-select as NOT NULL, so the same row is joined by id from the same ORDER BY ... LIMIT 1 (same result, nullable).
SELECT c.id, c.kind, c.unit_id, c.fleet_id, c.title, c.last_message_at,
       lm.body AS last_body, lm.sender_kind AS last_sender_kind,
       (SELECT count(*)::int FROM message x
         WHERE x.conversation_id = c.id AND x.sender_kind = 'operator' AND x.read_at IS NULL) AS unread
FROM conversation c
LEFT JOIN message lm ON lm.id = (SELECT id FROM message WHERE conversation_id = c.id
                                 ORDER BY created_at DESC, id DESC LIMIT 1)
ORDER BY (c.kind = 'broadcast') DESC, c.last_message_at DESC NULLS LAST, c.id;

-- name: ChatBroadcastTargetsAll :many
-- Old text: broadcastTargets (:134), target 'all'. No ORDER BY, like the old query.
SELECT id FROM unit WHERE is_active AND devices->>'tablet' IS NOT NULL;

-- name: ChatBroadcastTargetsFleet :many
-- Old text: broadcastTargets (:134), one fleet: its active assignments and its loader. No ORDER BY, like the old query.
-- A fleet keyed on a front has no loader: the old row is null, counted as a recipient and published to the channel
-- `ui:unit:null` (old bug since 9834d03, copied as is).
SELECT fa.unit_id AS id FROM fleet_assignment fa WHERE fa.fleet_id = @fleet_id AND fa.ended_at IS NULL
UNION SELECT coalesce(loader_unit_id, 'null') FROM fleet WHERE id = @fleet_id;
