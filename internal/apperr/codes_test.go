package apperr_test

import (
	"net/http"
	"testing"

	"github.com/perspective-team/fms-be/internal/apperr"
)

// Every custom code the old M: and A:server services throw (grep AppError( in perspective-fms dev),
// with the status of that call.
func TestCustomCodeStatusPhase5(t *testing.T) {
	cases := []struct {
		code apperr.Code
		wire string
		want int
	}{
		{apperr.CodeFleetInvalid, "FLEET_INVALID", http.StatusBadRequest},
		{apperr.CodeFleetImportFile, "FLEET_IMPORT_FILE", http.StatusBadRequest},
		{apperr.CodeFleetImportInvalid, "FLEET_IMPORT_INVALID", http.StatusBadRequest},
		{apperr.CodeMaterialUnitKind, "MATERIAL_UNIT_KIND", http.StatusBadRequest},
		{apperr.CodeMaterialUnknown, "MATERIAL_UNKNOWN", http.StatusBadRequest},
		{apperr.CodeMaterialModelUnknown, "MATERIAL_MODEL_UNKNOWN", http.StatusBadRequest},
		{apperr.CodeAccessInvalid, "ACCESS_INVALID", http.StatusBadRequest},
		{apperr.CodeMasterModelUnknown, "MASTER_MODEL_UNKNOWN", http.StatusBadRequest},
		{apperr.CodeSignTextRequired, "SIGN_TEXT_REQUIRED", http.StatusBadRequest},
		{apperr.CodeSignNoRoad, "SIGN_NO_ROAD", http.StatusBadRequest},
		{apperr.CodeSignLimitRequired, "SIGN_LIMIT_REQUIRED", http.StatusBadRequest},
		{apperr.CodeStaNoRoad, "STA_NO_ROAD", http.StatusBadRequest},
		{apperr.CodeDxfEmpty, "DXF_EMPTY", http.StatusBadRequest},
		{apperr.CodeDxfTooMany, "DXF_TOO_MANY", http.StatusBadRequest},
		{apperr.CodeDxfRowInvalid, "DXF_ROW_INVALID", http.StatusBadRequest},
		{apperr.CodeDxfInvalid, "DXF_INVALID", http.StatusBadRequest},
		{apperr.CodeRoadSameAnchor, "ROAD_SAME_ANCHOR", http.StatusBadRequest},
		{apperr.CodeRoadTooShort, "ROAD_TOO_SHORT", http.StatusBadRequest},
		{apperr.CodeDestinationParent, "DESTINATION_PARENT", http.StatusBadRequest},
		{apperr.CodeDestinationEmpty, "DESTINATION_EMPTY", http.StatusBadRequest},
		{apperr.CodeDestinationOverlap, "DESTINATION_OVERLAP", http.StatusBadRequest},
		{apperr.CodeDestinationTooFar, "DESTINATION_TOO_FAR", http.StatusBadRequest},
		{apperr.CodeDestinationLocked, "DESTINATION_LOCKED", http.StatusBadRequest},
		{apperr.CodeGeofenceNodeType, "GEOFENCE_NODE_TYPE", http.StatusBadRequest},
		{apperr.CodeGeofenceNodeFar, "GEOFENCE_NODE_FAR", http.StatusBadRequest},
		{apperr.CodeShiftInvalid, "SHIFT_INVALID", http.StatusBadRequest},

		{apperr.CodeFleetInUse, "FLEET_IN_USE", http.StatusConflict},
		{apperr.CodeFleetNameTaken, "FLEET_NAME_TAKEN", http.StatusConflict},
		{apperr.CodeFleetFrontInUse, "FLEET_FRONT_IN_USE", http.StatusConflict},
		{apperr.CodeFleetRouteConfirm, "FLEET_ROUTE_CONFIRM", http.StatusConflict},
		{apperr.CodePayloadLast, "PAYLOAD_LAST", http.StatusConflict},
		{apperr.CodeMaterialExists, "MATERIAL_EXISTS", http.StatusConflict},
		{apperr.CodeMaterialLocked, "MATERIAL_LOCKED", http.StatusConflict},
		{apperr.CodeMaterialInActiveFleet, "MATERIAL_IN_ACTIVE_FLEET", http.StatusConflict},
		{apperr.CodeMaterialInUse, "MATERIAL_IN_USE", http.StatusConflict},
		{apperr.CodeReplaceNoFleet, "REPLACE_NO_FLEET", http.StatusConflict},
		{apperr.CodeReplaceNotBreakdown, "REPLACE_NOT_BREAKDOWN", http.StatusConflict},
		{apperr.CodeReplaceAlready, "REPLACE_ALREADY", http.StatusConflict},
		{apperr.CodeReplaceNotEligible, "REPLACE_NOT_ELIGIBLE", http.StatusConflict},
		{apperr.CodeReplaceReturnNotReady, "REPLACE_RETURN_NOT_READY", http.StatusConflict},
		{apperr.CodeReplaceReturnChanged, "REPLACE_RETURN_CHANGED", http.StatusConflict},
		{apperr.CodeAccessStale, "ACCESS_STALE", http.StatusConflict},
		{apperr.CodeSiteProfileActive, "SITE_PROFILE_ACTIVE", http.StatusConflict},
		{apperr.CodeSiteProfileLocked, "SITE_PROFILE_LOCKED", http.StatusConflict},
		{apperr.CodeMasterExists, "MASTER_EXISTS", http.StatusConflict},
		{apperr.CodeMasterBuiltIn, "MASTER_BUILT_IN", http.StatusConflict},
		{apperr.CodeMasterInUse, "MASTER_IN_USE", http.StatusConflict},
		{apperr.CodeMasterStale, "MASTER_STALE", http.StatusConflict},
		{apperr.CodeUnitLoaderActive, "UNIT_LOADER_ACTIVE", http.StatusConflict},
		{apperr.CodeUnitInSession, "UNIT_IN_SESSION", http.StatusConflict},
		{apperr.CodeOperatorInSession, "OPERATOR_IN_SESSION", http.StatusConflict},
		{apperr.CodeNikTaken, "NIK_TAKEN", http.StatusConflict},
		{apperr.CodeRoadCodeExists, "ROAD_CODE_EXISTS", http.StatusConflict},
		{apperr.CodeRoadInFleet, "ROAD_IN_FLEET", http.StatusConflict},
		{apperr.CodeRoadCutsOff, "ROAD_CUTS_OFF", http.StatusConflict},
		{apperr.CodeRoadSite, "ROAD_SITE", http.StatusConflict},
		{apperr.CodeRoadUsed, "ROAD_USED", http.StatusConflict},
		{apperr.CodeRouteRoadInactive, "ROUTE_ROAD_INACTIVE", http.StatusConflict},
		{apperr.CodeDestinationExists, "DESTINATION_EXISTS", http.StatusConflict},
		{apperr.CodeDestinationDelete, "DESTINATION_DELETE", http.StatusConflict},
		{apperr.CodeGeofenceStale, "GEOFENCE_STALE", http.StatusConflict},
		{apperr.CodeGeofenceInFleet, "GEOFENCE_IN_FLEET", http.StatusConflict},
		{apperr.CodeGeofenceRouteConfirm, "GEOFENCE_ROUTE_CONFIRM", http.StatusConflict},
		{apperr.CodeShiftPlanStale, "SHIFT_PLAN_STALE", http.StatusConflict},
		{apperr.CodeShiftTransitionStarted, "SHIFT_TRANSITION_STARTED", http.StatusConflict},
		{apperr.CodeShiftNothingScheduled, "SHIFT_NOTHING_SCHEDULED", http.StatusConflict},

		{apperr.CodeFleetImportTooBig, "FLEET_IMPORT_TOO_BIG", http.StatusRequestEntityTooLarge},
		{apperr.CodeDxfTooBig, "DXF_TOO_BIG", http.StatusRequestEntityTooLarge},

		{apperr.CodeNoRoute, "NO_ROUTE", http.StatusUnprocessableEntity},
		{apperr.CodeDestinationNoRoad, "DESTINATION_NO_ROAD", http.StatusUnprocessableEntity},
		{apperr.CodeGeofenceNodeNoRoute, "GEOFENCE_NODE_NO_ROUTE", http.StatusUnprocessableEntity},
	}
	seen := map[apperr.Code]bool{}
	for _, c := range cases {
		if string(c.code) != c.wire {
			t.Errorf("code constant for %s has value %q", c.wire, c.code)
		}
		if got := apperr.Status(c.code); got != c.want {
			t.Errorf("Status(%s) = %d, want %d", c.wire, got, c.want)
		}
		if seen[c.code] {
			t.Errorf("%s listed twice", c.wire)
		}
		seen[c.code] = true
	}
	// 26 x 400, 40 x 409, 2 x 413, 3 x 422: a code dropped from the table must not pass silently. (WORKER_OFFLINE, the
	// 503, left with old e8817d3e: a site profile switch no longer asks the worker.)
	if len(cases) != 71 {
		t.Errorf("table has %d codes, want 71", len(cases))
	}
}

// Codes added on old dev 09a6923 (unit assign, base maps, overlays), with the status of each AppError call.
func TestCustomCodeStatusCatchUp(t *testing.T) {
	cases := []codeCase{
		{apperr.CodeUnitLoaded, "UNIT_LOADED", http.StatusConflict},
		{apperr.CodeUnitEmpty, "UNIT_EMPTY", http.StatusConflict},
		{apperr.CodeFileTooBig, "FILE_TOO_BIG", http.StatusRequestEntityTooLarge},
		{apperr.CodeFileType, "FILE_TYPE", http.StatusUnsupportedMediaType},
		{apperr.CodePartTooBig, "PART_TOO_BIG", http.StatusRequestEntityTooLarge},
		{apperr.CodeUploadClosed, "UPLOAD_CLOSED", http.StatusConflict},
		{apperr.CodePartsMissing, "PARTS_MISSING", http.StatusConflict},
		{apperr.CodeSizeMismatch, "SIZE_MISMATCH", http.StatusBadRequest},
		{apperr.CodeDiskFull, "DISK_FULL", http.StatusInsufficientStorage},
		{apperr.CodeBasemapNotReady, "BASEMAP_NOT_READY", http.StatusConflict},
		{apperr.CodeBasemapActive, "BASEMAP_ACTIVE", http.StatusConflict},
		{apperr.CodeBasemapProcessing, "BASEMAP_PROCESSING", http.StatusConflict},
		{apperr.CodeOutOfRegion, "OUT_OF_REGION", http.StatusBadRequest},
	}
	checkCodeStatus(t, cases)
}

// Codes of the site editor catch-up (old 1cc71e5, 5621bd9), with the status of each AppError call (geofences.service.ts,
// roads.service.ts at old 2258cc9e).
func TestCustomCodeStatusSiteEditor(t *testing.T) {
	checkCodeStatus(t, []codeCase{
		{apperr.CodeUrgentType, "URGENT_TYPE", http.StatusBadRequest},
		{apperr.CodeUrgentMaterial, "URGENT_MATERIAL", http.StatusBadRequest},
		{apperr.CodeUrgentTarget, "URGENT_TARGET", http.StatusBadRequest},
		{apperr.CodeDestinationMoveOverlap, "DESTINATION_MOVE_OVERLAP", http.StatusBadRequest},
		{apperr.CodeNodeOffRoad, "NODE_OFF_ROAD", http.StatusBadRequest},
		{apperr.CodeNodeRouteConfirm, "NODE_ROUTE_CONFIRM", http.StatusConflict},
		{apperr.CodeRoadRouteConfirm, "ROAD_ROUTE_CONFIRM", http.StatusConflict},
		{apperr.CodeNodeExists, "NODE_EXISTS", http.StatusConflict},
	})
}

func TestMultiSiteCodes(t *testing.T) {
	checkCodeStatus(t, []codeCase{
		{apperr.CodePasswordChangeRequired, "PASSWORD_CHANGE_REQUIRED", http.StatusForbidden},
		{apperr.CodeUsernameTaken, "USERNAME_TAKEN", http.StatusConflict},
		{apperr.CodeRoleNameTaken, "ROLE_NAME_TAKEN", http.StatusConflict},
		{apperr.CodeRoleBuiltin, "ROLE_BUILTIN", http.StatusBadRequest},
		{apperr.CodeRoleInUse, "ROLE_IN_USE", http.StatusConflict},
		{apperr.CodeFleetLimit, "FLEET_LIMIT", http.StatusBadRequest},
		{apperr.CodeHaulPlanFile, "HAUL_PLAN_FILE", http.StatusBadRequest},
		{apperr.CodeHaulPlanTooBig, "HAUL_PLAN_TOO_BIG", http.StatusRequestEntityTooLarge},
		{apperr.CodeUnavailable, "UNAVAILABLE", http.StatusServiceUnavailable},
	})
}

type codeCase struct {
	code apperr.Code
	wire string
	want int
}

func checkCodeStatus(t *testing.T, cases []codeCase) {
	t.Helper()
	for _, c := range cases {
		if string(c.code) != c.wire {
			t.Errorf("code constant for %s has value %q", c.wire, c.code)
		}
		if got := apperr.Status(c.code); got != c.want {
			t.Errorf("Status(%s) = %d, want %d", c.wire, got, c.want)
		}
	}
}
