// Package chat is the message part of the API that the tablet uses: the operator sends a message to the dispatcher,
// reads the conversation and marks the dispatcher's messages read (port of M:chat, the operator side).
package chat

import "github.com/perspective-team/fms-be/internal/jsjson"

// Sender kinds of a message (the table's check constraint), also the two readers of a conversation.
const (
	KindOperator   = "operator"
	KindDispatcher = "dispatcher"
)

// UnitConversationPrefix starts the id of a unit's conversation ("unit:DT-101").
const UnitConversationPrefix = "unit:"

// MessageDTO is MessageDto (M:chat/chat.repository.ts:5). Field order is the order of the keys of the old object (the
// SELECT columns; toDto overwrites createdAt and readAt in place).
type MessageDTO struct {
	ID             int64        `json:"id"`
	ConversationID string       `json:"conversationId"`
	SenderKind     string       `json:"senderKind"`
	SenderUserID   *string      `json:"senderUserId"`
	SenderUnitID   *string      `json:"senderUnitId"`
	SenderName     *string      `json:"senderName"`
	Body           string       `json:"body"`
	QuickCode      *string      `json:"quickCode"`
	CreatedAt      jsjson.Time  `json:"createdAt"`
	ReadAt         *jsjson.Time `json:"readAt"`
}

// ReadResult is the answer of Read: how many messages it marked (`{ read: n }`).
type ReadResult struct {
	Read int `json:"read"`
}

// readEvent is the data of the `message` UI event that tells the sender its messages were read
// (chat.service.ts:104, key order of the literal).
type readEvent struct {
	Kind           string      `json:"kind"`
	ConversationID string      `json:"conversationId"`
	IDs            []int64     `json:"ids"`
	ReadAt         jsjson.Time `json:"readAt"`
	Reader         string      `json:"reader"`
}
