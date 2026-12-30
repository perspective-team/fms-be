// Package apperr holds the error codes and the error type shared by every API response.
package apperr

import "net/http"

// Code is the machine readable error code sent to clients. Values match the old backend.
type Code string

const (
	CodeUnauthorized Code = "UNAUTHORIZED"
	CodeForbidden    Code = "FORBIDDEN"
	CodeNotFound     Code = "NOT_FOUND"
	CodeBadRequest   Code = "BAD_REQUEST"
	CodeConflict     Code = "CONFLICT"
	CodeValidation   Code = "VALIDATION"
	CodeInternal     Code = "INTERNAL"
)

// Custom codes of the old services, each with its own status (A:server/modules/auth/auth.service.ts,
// A:server/modules/tablet/tablet.service.ts).
const (
	CodeInvalidCredentials  Code = "INVALID_CREDENTIALS"   //nolint:gosec // G101: an error code, not a secret. 401
	CodeTooManyAttempts     Code = "TOO_MANY_ATTEMPTS"     // 429
	CodeTabletLoginRequired Code = "TABLET_LOGIN_REQUIRED" // 401
	CodeInvalidPin          Code = "INVALID_PIN"           // 401
	CodePinCooldown         Code = "PIN_COOLDOWN"          // 429
	CodeHMBelowStart        Code = "HM_BELOW_START"        // 400
	CodeHMLargeGap          Code = "HM_LARGE_GAP"          // 400
	CodeP2HRequired         Code = "P2H_REQUIRED"          // 409
	CodeFitCheckDone        Code = "FIT_CHECK_DONE"        // 409
	CodeUnitBreakdown       Code = "UNIT_BREAKDOWN"        // 409
	CodeAlreadyOperating    Code = "ALREADY_OPERATING"     // 409
	CodeNoAssignment        Code = "NO_ASSIGNMENT"         // 409
	CodeNoteRequired        Code = "NOTE_REQUIRED"         // 400
)

// Custom codes of the control room services (M: in the old repo), Phase 5. Each has the status of the
// old AppError call, shown after the name. A code is thrown with one status only.
const (
	// Fleets, materials, access, master data, roads, geofences, shifts: 400.
	CodeFleetInvalid         Code = "FLEET_INVALID"          // 400
	CodeFleetImportFile      Code = "FLEET_IMPORT_FILE"      // 400
	CodeFleetImportInvalid   Code = "FLEET_IMPORT_INVALID"   // 400
	CodeMaterialUnitKind     Code = "MATERIAL_UNIT_KIND"     // 400
	CodeMaterialUnknown      Code = "MATERIAL_UNKNOWN"       // 400
	CodeMaterialModelUnknown Code = "MATERIAL_MODEL_UNKNOWN" // 400
	CodeAccessInvalid        Code = "ACCESS_INVALID"         // 400
	CodeMasterModelUnknown   Code = "MASTER_MODEL_UNKNOWN"   // 400
	CodeSignTextRequired     Code = "SIGN_TEXT_REQUIRED"     // 400
	CodeSignNoRoad           Code = "SIGN_NO_ROAD"           // 400
	CodeSignLimitRequired    Code = "SIGN_LIMIT_REQUIRED"    // 400
	CodeStaNoRoad            Code = "STA_NO_ROAD"            // 400
	CodeDxfEmpty             Code = "DXF_EMPTY"              // 400
	CodeDxfTooMany           Code = "DXF_TOO_MANY"           // 400
	CodeDxfRowInvalid        Code = "DXF_ROW_INVALID"        // 400
	CodeDxfInvalid           Code = "DXF_INVALID"            // 400
	CodeRoadSameAnchor       Code = "ROAD_SAME_ANCHOR"       // 400
	CodeRoadTooShort         Code = "ROAD_TOO_SHORT"         // 400
	CodeDestinationParent    Code = "DESTINATION_PARENT"     // 400
	CodeDestinationEmpty     Code = "DESTINATION_EMPTY"      // 400
	CodeDestinationOverlap   Code = "DESTINATION_OVERLAP"    // 400
	CodeDestinationTooFar    Code = "DESTINATION_TOO_FAR"    // 400
	CodeDestinationLocked    Code = "DESTINATION_LOCKED"     // 400
	CodeGeofenceNodeType     Code = "GEOFENCE_NODE_TYPE"     // 400
	CodeGeofenceNodeFar      Code = "GEOFENCE_NODE_FAR"      // 400
	CodeShiftInvalid         Code = "SHIFT_INVALID"          // 400

	// 409: the data changed or is in use.
	CodeFleetInUse             Code = "FLEET_IN_USE"
	CodeFleetNameTaken         Code = "FLEET_NAME_TAKEN"
	CodeFleetFrontInUse        Code = "FLEET_FRONT_IN_USE"
	CodeFleetRouteConfirm      Code = "FLEET_ROUTE_CONFIRM"
	CodePayloadLast            Code = "PAYLOAD_LAST"
	CodeMaterialExists         Code = "MATERIAL_EXISTS"
	CodeMaterialLocked         Code = "MATERIAL_LOCKED"
	CodeMaterialInActiveFleet  Code = "MATERIAL_IN_ACTIVE_FLEET"
	CodeMaterialInUse          Code = "MATERIAL_IN_USE"
	CodeReplaceNoFleet         Code = "REPLACE_NO_FLEET"
	CodeReplaceNotBreakdown    Code = "REPLACE_NOT_BREAKDOWN"
	CodeReplaceAlready         Code = "REPLACE_ALREADY"
	CodeReplaceNotEligible     Code = "REPLACE_NOT_ELIGIBLE"
	CodeReplaceReturnNotReady  Code = "REPLACE_RETURN_NOT_READY"
	CodeReplaceReturnChanged   Code = "REPLACE_RETURN_CHANGED" // replaceConflict() in fleets.service.ts is always 409
	CodeAccessStale            Code = "ACCESS_STALE"
	CodeSiteProfileActive      Code = "SITE_PROFILE_ACTIVE"
	CodeSiteProfileLocked      Code = "SITE_PROFILE_LOCKED"
	CodeMasterExists           Code = "MASTER_EXISTS"
	CodeMasterBuiltIn          Code = "MASTER_BUILT_IN"
	CodeMasterInUse            Code = "MASTER_IN_USE"
	CodeMasterStale            Code = "MASTER_STALE"
	CodeUnitLoaderActive       Code = "UNIT_LOADER_ACTIVE"
	CodeUnitInSession          Code = "UNIT_IN_SESSION"
	CodeOperatorInSession      Code = "OPERATOR_IN_SESSION"
	CodeNikTaken               Code = "NIK_TAKEN"
	CodeRoadCodeExists         Code = "ROAD_CODE_EXISTS"
	CodeRoadInFleet            Code = "ROAD_IN_FLEET"
	CodeRoadCutsOff            Code = "ROAD_CUTS_OFF"
	CodeRoadSite               Code = "ROAD_SITE"
	CodeRoadUsed               Code = "ROAD_USED"
	CodeRouteRoadInactive      Code = "ROUTE_ROAD_INACTIVE"
	CodeDestinationExists      Code = "DESTINATION_EXISTS"
	CodeDestinationDelete      Code = "DESTINATION_DELETE"
	CodeGeofenceStale          Code = "GEOFENCE_STALE"
	CodeGeofenceInFleet        Code = "GEOFENCE_IN_FLEET"
	CodeGeofenceRouteConfirm   Code = "GEOFENCE_ROUTE_CONFIRM"
	CodeShiftPlanStale         Code = "SHIFT_PLAN_STALE"
	CodeShiftTransitionStarted Code = "SHIFT_TRANSITION_STARTED"
	CodeShiftNothingScheduled  Code = "SHIFT_NOTHING_SCHEDULED"

	// 413: an upload over the size limit (checked by the controller, before the file is read).
	CodeFleetImportTooBig Code = "FLEET_IMPORT_TOO_BIG"
	CodeDxfTooBig         Code = "DXF_TOO_BIG"

	// 422: the request is well formed but the road network cannot do it.
	CodeNoRoute             Code = "NO_ROUTE"
	CodeDestinationNoRoad   Code = "DESTINATION_NO_ROAD"
	CodeGeofenceNodeNoRoute Code = "GEOFENCE_NODE_NO_ROUTE"
)

// Codes added on old dev after the Phase 5 baseline (catch-up C0): unit assign (M:dispatch/dispatch.service.ts),
// base map upload (M:site-map/basemap.{controller,service}.ts) and design overlays (M:site-map/overlay.service.ts).
const (
	CodeUnitLoaded        Code = "UNIT_LOADED"        // 409
	CodeUnitEmpty         Code = "UNIT_EMPTY"         // 409
	CodeFileTooBig        Code = "FILE_TOO_BIG"       // 413
	CodeFileType          Code = "FILE_TYPE"          // 415
	CodePartTooBig        Code = "PART_TOO_BIG"       // 413
	CodeUploadClosed      Code = "UPLOAD_CLOSED"      // 409
	CodePartsMissing      Code = "PARTS_MISSING"      // 409, extra "missing" (part numbers)
	CodeSizeMismatch      Code = "SIZE_MISMATCH"      // 400
	CodeDiskFull          Code = "DISK_FULL"          // 507
	CodeBasemapNotReady   Code = "BASEMAP_NOT_READY"  // 409
	CodeBasemapActive     Code = "BASEMAP_ACTIVE"     // 409
	CodeBasemapProcessing Code = "BASEMAP_PROCESSING" // 409
	CodeOutOfRegion       Code = "OUT_OF_REGION"      // 400, extra "suggestedEpsg" (number or null) on preview
)

// Codes from the site editor catch-up (old 1cc71e5, 5621bd9): urgent request material, road node edits.
const (
	CodeUrgentType             Code = "URGENT_TYPE"              // 400
	CodeUrgentMaterial         Code = "URGENT_MATERIAL"          // 400
	CodeUrgentTarget           Code = "URGENT_TARGET"            // 400
	CodeDestinationMoveOverlap Code = "DESTINATION_MOVE_OVERLAP" // 400
	CodeNodeOffRoad            Code = "NODE_OFF_ROAD"            // 400
	CodeNodeRouteConfirm       Code = "NODE_ROUTE_CONFIRM"       // 409
	CodeRoadRouteConfirm       Code = "ROAD_ROUTE_CONFIRM"       // 409
	CodeNodeExists             Code = "NODE_EXISTS"              // 409
)

// Codes of the multi-site catch-up (old 6c092b5).
const (
	CodePasswordChangeRequired Code = "PASSWORD_CHANGE_REQUIRED" // 403
	CodeUsernameTaken          Code = "USERNAME_TAKEN"           // 409
	CodeRoleNameTaken          Code = "ROLE_NAME_TAKEN"          // 409
	CodeRoleBuiltin            Code = "ROLE_BUILTIN"             // 400
	CodeRoleInUse              Code = "ROLE_IN_USE"              // 409
	CodeFleetLimit             Code = "FLEET_LIMIT"              // 400
	CodeHaulPlanFile           Code = "HAUL_PLAN_FILE"           // 400
	CodeHaulPlanTooBig         Code = "HAUL_PLAN_TOO_BIG"        // 413
	CodeUnavailable            Code = "UNAVAILABLE"              // 503
)

// statusOf is the HTTP status of each code. A read-only lookup table.
var statusOf = map[Code]int{
	CodeUnauthorized: http.StatusUnauthorized, CodeInvalidCredentials: http.StatusUnauthorized,
	CodeTabletLoginRequired: http.StatusUnauthorized, CodeInvalidPin: http.StatusUnauthorized,
	CodeForbidden: http.StatusForbidden,
	CodeNotFound:  http.StatusNotFound,

	CodeBadRequest: http.StatusBadRequest, CodeValidation: http.StatusBadRequest, CodeHMBelowStart: http.StatusBadRequest,
	CodeHMLargeGap: http.StatusBadRequest, CodeNoteRequired: http.StatusBadRequest,
	CodeFleetInvalid: http.StatusBadRequest, CodeFleetImportFile: http.StatusBadRequest,
	CodeFleetImportInvalid: http.StatusBadRequest, CodeMaterialUnitKind: http.StatusBadRequest,
	CodeMaterialUnknown: http.StatusBadRequest, CodeMaterialModelUnknown: http.StatusBadRequest,
	CodeAccessInvalid: http.StatusBadRequest, CodeMasterModelUnknown: http.StatusBadRequest,
	CodeSignTextRequired: http.StatusBadRequest, CodeSignNoRoad: http.StatusBadRequest,
	CodeSignLimitRequired: http.StatusBadRequest, CodeStaNoRoad: http.StatusBadRequest,
	CodeDxfEmpty: http.StatusBadRequest, CodeDxfTooMany: http.StatusBadRequest,
	CodeDxfRowInvalid: http.StatusBadRequest, CodeDxfInvalid: http.StatusBadRequest,
	CodeRoadSameAnchor: http.StatusBadRequest, CodeRoadTooShort: http.StatusBadRequest,
	CodeDestinationParent: http.StatusBadRequest, CodeDestinationEmpty: http.StatusBadRequest,
	CodeDestinationOverlap: http.StatusBadRequest, CodeDestinationTooFar: http.StatusBadRequest,
	CodeDestinationLocked: http.StatusBadRequest, CodeGeofenceNodeType: http.StatusBadRequest,
	CodeGeofenceNodeFar: http.StatusBadRequest, CodeShiftInvalid: http.StatusBadRequest,

	CodeConflict: http.StatusConflict, CodeP2HRequired: http.StatusConflict, CodeFitCheckDone: http.StatusConflict,
	CodeUnitBreakdown: http.StatusConflict, CodeAlreadyOperating: http.StatusConflict, CodeNoAssignment: http.StatusConflict,
	CodeFleetInUse: http.StatusConflict, CodeFleetNameTaken: http.StatusConflict,
	CodeFleetFrontInUse: http.StatusConflict, CodeFleetRouteConfirm: http.StatusConflict,
	CodePayloadLast: http.StatusConflict, CodeMaterialExists: http.StatusConflict,
	CodeMaterialLocked: http.StatusConflict, CodeMaterialInActiveFleet: http.StatusConflict,
	CodeMaterialInUse: http.StatusConflict, CodeReplaceNoFleet: http.StatusConflict,
	CodeReplaceNotBreakdown: http.StatusConflict, CodeReplaceAlready: http.StatusConflict,
	CodeReplaceNotEligible: http.StatusConflict, CodeReplaceReturnNotReady: http.StatusConflict,
	CodeReplaceReturnChanged: http.StatusConflict, CodeAccessStale: http.StatusConflict,
	CodeSiteProfileActive: http.StatusConflict, CodeSiteProfileLocked: http.StatusConflict,
	CodeMasterExists: http.StatusConflict, CodeMasterBuiltIn: http.StatusConflict,
	CodeMasterInUse: http.StatusConflict, CodeMasterStale: http.StatusConflict,
	CodeUnitLoaderActive: http.StatusConflict, CodeUnitInSession: http.StatusConflict,
	CodeOperatorInSession: http.StatusConflict, CodeNikTaken: http.StatusConflict,
	CodeRoadCodeExists: http.StatusConflict, CodeRoadInFleet: http.StatusConflict,
	CodeRoadCutsOff: http.StatusConflict, CodeRoadSite: http.StatusConflict, CodeRoadUsed: http.StatusConflict,
	CodeRouteRoadInactive: http.StatusConflict, CodeDestinationExists: http.StatusConflict,
	CodeDestinationDelete: http.StatusConflict, CodeGeofenceStale: http.StatusConflict,
	CodeGeofenceInFleet: http.StatusConflict, CodeGeofenceRouteConfirm: http.StatusConflict,
	CodeShiftPlanStale: http.StatusConflict, CodeShiftTransitionStarted: http.StatusConflict,
	CodeShiftNothingScheduled: http.StatusConflict,

	CodeFleetImportTooBig: http.StatusRequestEntityTooLarge, CodeDxfTooBig: http.StatusRequestEntityTooLarge,

	CodeNoRoute: http.StatusUnprocessableEntity, CodeDestinationNoRoad: http.StatusUnprocessableEntity,
	CodeGeofenceNodeNoRoute: http.StatusUnprocessableEntity,

	CodeTooManyAttempts: http.StatusTooManyRequests, CodePinCooldown: http.StatusTooManyRequests,

	CodeInternal: http.StatusInternalServerError,

	CodeUnitLoaded: http.StatusConflict, CodeUnitEmpty: http.StatusConflict,
	CodeFileTooBig: http.StatusRequestEntityTooLarge, CodeFileType: http.StatusUnsupportedMediaType,
	CodePartTooBig: http.StatusRequestEntityTooLarge, CodeUploadClosed: http.StatusConflict,
	CodePartsMissing: http.StatusConflict, CodeSizeMismatch: http.StatusBadRequest,
	CodeDiskFull: http.StatusInsufficientStorage, CodeBasemapNotReady: http.StatusConflict,
	CodeBasemapActive: http.StatusConflict, CodeBasemapProcessing: http.StatusConflict,
	CodeOutOfRegion: http.StatusBadRequest,

	CodeUrgentType: http.StatusBadRequest, CodeUrgentMaterial: http.StatusBadRequest,
	CodeUrgentTarget: http.StatusBadRequest, CodeDestinationMoveOverlap: http.StatusBadRequest,
	CodeNodeOffRoad: http.StatusBadRequest, CodeNodeRouteConfirm: http.StatusConflict,
	CodeRoadRouteConfirm: http.StatusConflict, CodeNodeExists: http.StatusConflict,

	CodePasswordChangeRequired: http.StatusForbidden, CodeUsernameTaken: http.StatusConflict,
	CodeRoleNameTaken: http.StatusConflict, CodeRoleBuiltin: http.StatusBadRequest, CodeRoleInUse: http.StatusConflict,
	CodeFleetLimit: http.StatusBadRequest, CodeHaulPlanFile: http.StatusBadRequest,
	CodeHaulPlanTooBig: http.StatusRequestEntityTooLarge, CodeUnavailable: http.StatusServiceUnavailable,
}

// Status returns the HTTP status for a code. Unknown codes are treated as internal errors.
func Status(c Code) int {
	if s, ok := statusOf[c]; ok {
		return s
	}
	return http.StatusInternalServerError
}
