package tablet

// TabletSyncPayload is the content of a waiting item; the fields used depend on `kind`.
type TabletSyncPayload struct {
	Status       *string `json:"status,omitempty" doc:"kind status: the new status, not offline or breakdown."`
	ReasonCode   *string `json:"reasonCode,omitempty" nullable:"true" doc:"kind status: required, may be null."`
	CategoryCode *string `json:"categoryCode,omitempty" doc:"kind breakdown: required, for example B01."`
	Note         *string `json:"note,omitempty" doc:"kind breakdown: optional, at most 500 characters."`
	Body         *string `json:"body,omitempty" doc:"kind message: required, the text of the quick message."`
	QuickCode    *string `json:"quickCode,omitempty" doc:"kind message: required, only quick messages can wait."`
}

// TabletSyncItem is one tap that waited for the network.
type TabletSyncItem struct {
	ClientID  *string            `json:"clientId,omitempty" doc:"Required. Id made at the tap, ^[\\w-]{8,64}$; a resend with it is applied once."`
	SessionID *float64           `json:"sessionId,omitempty" doc:"Required. session.id of the state when the operator tapped."`
	UnitID    *string            `json:"unitId,omitempty" doc:"Required. Unit code."`
	At        *string            `json:"at,omitempty" doc:"Required. When the operator tapped (site clock of the tablet), ISO datetime with offset."`
	Kind      *string            `json:"kind,omitempty" doc:"Required. status, breakdown or message."`
	Payload   *TabletSyncPayload `json:"payload,omitempty" doc:"Required. The body of the direct call without clientId."`
}

// TabletSyncBody is syncSchema. Only the length of the list and each clientId fail the whole call; any other fault of an
// item is its own `rejected` result.
type TabletSyncBody struct {
	Items []TabletSyncItem `json:"items,omitempty" doc:"Required. 1 to 100 items."`
}

// SyncInput is POST /api/tablet/sync, read raw: one broken item must not refuse the others.
type SyncInput struct {
	RawBody []byte
}

// TabletSyncResultDTO is the outcome of one item.
type TabletSyncResultDTO struct {
	ClientID string  `json:"clientId"`
	Outcome  string  `json:"outcome" enum:"applied,recorded,rejected" doc:"applied: in force; recorded: kept as a record only; rejected: not accepted. All three are final: drop the item."`
	Code     *string `json:"code"`
	Message  *string `json:"message" doc:"What to show the operator, or null."`
}

// TabletSyncDTO holds the results. An item without a result failed on the server: keep it and send it again.
type TabletSyncDTO struct {
	Results []TabletSyncResultDTO `json:"results"`
}

// SyncOutput is `ok({ results })`.
type SyncOutput struct {
	Body struct {
		Data TabletSyncDTO `json:"data"`
	}
}
