package master

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds the 16 Master Data routes. anyUser is the middleware of the three lists (requireAccess() with no
// key: any logged-in user); master is the one of the overview and every write (requireAccess('master')). Both run
// before the input is read.
func RegisterRoutes(api huma.API, h *Handler, anyUser, master func(huma.Context, func(huma.Context))) {
	tags := []string{"master"}
	anyUserMW, writer := huma.Middlewares{anyUser}, huma.Middlewares{master}
	op := func(id, method, path, summary string, status int, mw huma.Middlewares, desc string) huma.Operation {
		return huma.Operation{
			OperationID: id, Method: method, Path: path, Summary: summary, Tags: tags, DefaultStatus: status,
			Middlewares: mw, Description: desc,
		}
	}
	const (
		bodyNote = "JSON body, checked field by field in this order; "
		keyNote  = "The key in the URL is upper-cased and must be 2 to 20 characters of letters, digits, hyphens, single spaces. "
		stale    = "expectUpdatedAt (optional ISO date-time with Z or an offset): the updatedAt the form was opened with, a different one is 409 MASTER_STALE. "
		unitBody = bodyNote + "[id (create only; trimmed, upper case, like DT-110 or ADT 108),] modelId (an equipment model), year (integer 1990 to 2100 or null), " +
			"hmStart (0 to 999999), haulGroup (optional: internal, external or null; left out on an update it stays), gpsImei, fuelFlowMeter, dashcam, tablet (text of at most 40 characters or null; every one is required), isActive. "
		operatorBody = bodyNote + "[id (create only; like OPR-1050 or OPR-W0001),] name (2 to 80), employeeNo (NIK: 4 to 30 characters A-Z 0-9 -, or null), " +
			"crew (A or B), role (operator, operator_spare, supervisor, mechanic), title (up to 60 or null), simperNumber (up to 40 or null), " +
			"simperPermits (comma separated, up to 160 or null), simperExpiry (YYYY-MM-DD or null; required when there is a simperNumber), isActive, " +
			"pin (4 to 6 digits; on update null keeps the old PIN). "
		delayBody = bodyNote + "[code (create only; one letter and two digits, like S14),] category (standby, delay, maintenance), name (2 to 60), " +
			"pinned (optional, default false), isActive. "
		quickBody = bodyNote + "[code (create only; 1 to 3 letters and 2 to 3 digits, like Q10 or BC07),] kind (operator_to_dispatcher, " +
			"dispatcher_to_operator, broadcast), text (2 to 160), sort (integer 0 to 999), isActive. "
	)
	get, post, patch, del := http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete
	created, ok := http.StatusCreated, 0

	huma.Register(api, op("master-overview", get, "/api/master/overview", "Everything the Master Data editor shows", ok, writer, ""), h.Overview)

	huma.Register(api, op("master-delay-codes", get, "/api/master/delay-codes", "Every delay code", ok, anyUserMW, ""), h.DelayCodes)
	huma.Register(api, op("master-operators", get, "/api/master/operators", "Active operators without PIN and sim profile", ok, anyUserMW, ""), h.Operators)
	huma.Register(api, op("master-quick-messages", get, "/api/master/quick-messages", "Active quick messages per direction", ok, anyUserMW, ""), h.QuickMessages)

	huma.Register(api, op("master-units-create", post, "/api/master/units", "Add a unit", created, writer, unitBody), h.CreateUnit)
	huma.Register(api, op("master-units-update", patch, "/api/master/units/{id}", "Change a unit", ok, writer, keyNote+unitBody+stale), h.UpdateUnit)
	huma.Register(api, op("master-units-delete", del, "/api/master/units/{id}", "Delete a unit that has no history and is not a site unit", ok, writer, keyNote), h.DeleteUnit)

	huma.Register(api, op("master-operators-create", post, "/api/master/operators", "Add an operator", created, writer, operatorBody), h.CreateOperator)
	huma.Register(api, op("master-operators-update", patch, "/api/master/operators/{id}", "Change an operator", ok, writer, keyNote+operatorBody+stale), h.UpdateOperator)
	huma.Register(api, op("master-operators-delete", del, "/api/master/operators/{id}", "Delete an operator that has no history and is not a site operator", ok, writer, keyNote), h.DeleteOperator)

	huma.Register(api, op("master-delay-codes-create", post, "/api/master/delay-codes", "Add a delay code", created, writer, delayBody), h.CreateDelayCode)
	huma.Register(api, op("master-delay-codes-update", patch, "/api/master/delay-codes/{code}", "Change a delay code", ok, writer, keyNote+delayBody), h.UpdateDelayCode)
	huma.Register(api, op("master-delay-codes-delete", del, "/api/master/delay-codes/{code}", "Delete a delay code that is not used and is not a site code", ok, writer, keyNote), h.DeleteDelayCode)

	huma.Register(api, op("master-quick-messages-create", post, "/api/master/quick-messages", "Add a quick message", created, writer, quickBody), h.CreateQuickMessage)
	huma.Register(api, op("master-quick-messages-update", patch, "/api/master/quick-messages/{code}", "Change a quick message", ok, writer, keyNote+quickBody), h.UpdateQuickMessage)
	huma.Register(api, op("master-quick-messages-delete", del, "/api/master/quick-messages/{code}", "Delete a quick message that is not used and is not a site message", ok, writer, keyNote), h.DeleteQuickMessage)
}
