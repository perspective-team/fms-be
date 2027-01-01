-- name: ChatConversationExists :one
-- Old text: M:chat/chat.repository.ts conversationExists (:73).
SELECT id FROM conversation WHERE id = @id;

-- name: ChatInsertMessage :one
-- Old text: insertMessage (:81). No row back = the same client id was already stored.
INSERT INTO message (conversation_id, sender_kind, sender_user_id, sender_unit_id, body, quick_code, created_at,
                     meta, client_id)
VALUES (@conversation_id, @sender_kind, @sender_user_id, @sender_unit_id, @body, @quick_code, @created_at,
        @meta::jsonb, @client_id)
ON CONFLICT (conversation_id, client_id) WHERE client_id IS NOT NULL DO NOTHING
RETURNING id;

-- name: ChatTouchConversation :exec
UPDATE conversation SET last_message_at = greatest(last_message_at, @at::timestamptz) WHERE id = @id;

-- name: ChatMessageSent :one
SELECT EXISTS (SELECT 1 FROM message WHERE conversation_id = @conversation_id AND client_id = @client_id::text) AS sent;

-- name: ChatMessageByID :one
-- The old code chose this WHERE in JS (`m.id = ...` or the conversation and client id); here two queries. `sender_name`
-- is `coalesce(u.full_name, o.full_name)` there: sqlc types a coalesce of columns as NOT NULL, so the two names come
-- back separately and the service picks the first one that is set.
SELECT m.id, m.conversation_id, m.sender_kind, m.sender_user_id, m.sender_unit_id,
       u.full_name AS user_name, o.full_name AS operator_name, m.body, m.quick_code, m.created_at, m.read_at
FROM message m
LEFT JOIN app_user u ON u.id = m.sender_user_id
LEFT JOIN operator o ON o.id = (m.meta->>'operatorId')
WHERE m.id = @id;

-- name: ChatMessageByClientID :one
SELECT m.id, m.conversation_id, m.sender_kind, m.sender_user_id, m.sender_unit_id,
       u.full_name AS user_name, o.full_name AS operator_name, m.body, m.quick_code, m.created_at, m.read_at
FROM message m
LEFT JOIN app_user u ON u.id = m.sender_user_id
LEFT JOIN operator o ON o.id = (m.meta->>'operatorId')
WHERE m.conversation_id = @conversation_id AND m.client_id = @client_id;

-- name: ChatListMessages :many
-- Old text: listMessages (:52). Newest first; the caller reverses to oldest first.
SELECT m.id, m.conversation_id, m.sender_kind, m.sender_user_id, m.sender_unit_id,
       u.full_name AS user_name, o.full_name AS operator_name, m.body, m.quick_code, m.created_at, m.read_at
FROM message m
LEFT JOIN app_user u ON u.id = m.sender_user_id
LEFT JOIN operator o ON o.id = (m.meta->>'operatorId')
WHERE m.conversation_id = @conversation_id
ORDER BY m.created_at DESC, m.id DESC LIMIT @row_limit::int;

-- name: ChatMarkRead :many
-- Old text: markRead (:114). Marks the other side's unread messages.
UPDATE message SET read_at = @at::timestamptz
WHERE conversation_id = @conversation_id AND sender_kind = @from_kind AND read_at IS NULL
RETURNING id;
