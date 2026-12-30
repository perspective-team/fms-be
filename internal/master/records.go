package master

// The records of Master Data and their rules (A:lib/master-records.ts): the enums, the Indonesian messages (translated
// by the catalogue) and the parsed inputs of the four kinds. schema.go checks a body against these rules.

import (
	"regexp"
	"strings"

	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Wire values of the enums (master-records.ts:12-14).
var (
	operatorRoles    = []string{"operator", "operator_spare", "supervisor", "mechanic"}
	delayCategories  = []string{"standby", "delay", "maintenance"}
	quickKinds       = []string{"operator_to_dispatcher", "dispatcher_to_operator", "broadcast"}
	haulGroups       = []string{"internal", "external"}
	operatorCrews    = []string{"A", "B"}
	updatedAtPattern = buildDatetimePattern()
)

// Patterns of the ids (S:domain-enums.ts UNIT_ID_RE and master-records.ts). JS and Go agree on `$` (end of text only)
// and `\d` (ASCII digits).
const (
	unitIDPattern     = `^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`
	operatorIDPattern = `^[A-Z]{3}-[A-Z]?\d{2,4}$`
	delayCodePattern  = `^[A-Z]\d{2}$`
	quickCodePattern  = `^[A-Z]{1,3}\d{2,3}$`
	nikPattern        = `^[A-Z0-9-]{4,30}$`
	pinPattern        = `^\d{4,6}$`
	datePattern       = `^\d{4}-\d{2}-\d{2}$`
	// keyPattern is masterKeyParam: the key in the URL (a unit of the wbn profile is `ADT 108`).
	keyPattern = `^[A-Za-z0-9-]+(?: [A-Za-z0-9-]+){0,3}$`
)

var (
	unitIDRe     = regexp.MustCompile(unitIDPattern)
	operatorIDRe = regexp.MustCompile(operatorIDPattern)
	delayCodeRe  = regexp.MustCompile(delayCodePattern)
	quickCodeRe  = regexp.MustCompile(quickCodePattern)
	nikRe        = regexp.MustCompile(nikPattern)
	pinRe        = regexp.MustCompile(pinPattern)
	dateRe       = regexp.MustCompile(datePattern)
	keyRe        = regexp.MustCompile(keyPattern)
	updatedAtRe  = regexp.MustCompile(updatedAtPattern)
)

// Limits of the schemas.
const (
	keyMin       = 2
	keyMax       = 20
	yearMin      = 1990
	yearMax      = 2100
	hmMax        = 999_999
	imeiMax      = 40 // gpsImei, fuelFlowMeter, dashcam, tablet, simper number
	nameMin      = 2
	operatorMax  = 80
	titleMax     = 60
	permitsMax   = 160
	delayNameMax = 60
	quickTextMax = 160
	sortMin      = 0
	sortMax      = 999
	maxSafeInt   = 9007199254740991 // Number.MAX_SAFE_INTEGER, the bound of zod's .int()
	permitSep    = ","
)

// MASTER_MSG (master-records.ts:15): Indonesian source texts, translated through the catalogue.
const (
	msgNumber       = "Isi angka."
	msgUnitID       = "Format kode unit seperti DT-110 atau ADT 108: huruf besar dan angka, dipisah tanda hubung atau spasi."
	msgOperatorID   = "Format ID seperti OPR-1050 atau OPR-W0001: 3 huruf, tanda hubung, boleh 1 huruf, lalu 2 sampai 4 angka."
	msgDelayCode    = "Format kode seperti S14: 1 huruf lalu 2 angka."
	msgQuickCode    = "Format kode seperti Q10 atau BC07: 1 sampai 3 huruf lalu 2 sampai 3 angka."
	msgModel        = "Pilih model."
	msgYear         = "Tahun antara 1990 dan 2100."
	msgHM           = "HM antara 0 dan 999.999."
	msgName         = "Nama minimal 2 huruf."
	msgTooLong      = "Terlalu panjang."
	msgCrew         = "Pilih crew."
	msgRole         = "Pilih peran."
	msgDate         = "Tanggal tidak valid."
	msgSimperExpiry = "Isi tanggal berlaku SIMPER."
	msgPIN          = "PIN 4 sampai 6 angka."
	msgCategory     = "Pilih kategori."
	msgKind         = "Pilih arah pesan."
	msgText         = "Isi pesan minimal 2 huruf."
	msgSort         = "Urutan 0 sampai 999."
	msgNIK          = "NIK 4 sampai 30 karakter: huruf, angka, atau tanda hubung. Contoh BKA-192803."
)

// Devices keys of the unit row (devicesOf, master.repository.ts:126).
const (
	deviceGPS    = "gps_imei"
	deviceFuel   = "fuel_flow_meter"
	deviceCam    = "dashcam"
	deviceTablet = "tablet"
)

// Entities of audit_log and the first part of its actions (`<entity>_create`, `_update`, `_delete`).
const (
	entityUnit     = "unit"
	entityOperator = "operator"
	entityDelay    = "delay_code"
	entityQuick    = "quick_message"
)

// UnitInput is unitCreateSchema and unitUpdateSchema after zod: strings trimmed, the id upper case. ID is empty for
// an update (the key is in the URL). The json tags are the keys of the audit row (`{ ...input }`).
type UnitInput struct {
	ID      string  `json:"id,omitempty"`
	ModelID string  `json:"modelId"`
	Year    *int16  `json:"year"`
	HmStart float64 `json:"hmStart"`
	// HaulGroup is nil when the body leaves it out: an update keeps the old one.
	HaulGroup     **string `json:"haulGroup,omitempty"`
	GpsImei       *string  `json:"gpsImei"`
	FuelFlowMeter *string  `json:"fuelFlowMeter"`
	Dashcam       *string  `json:"dashcam"`
	Tablet        *string  `json:"tablet"`
	IsActive      bool     `json:"isActive"`
	// ExpectUpdatedAt is the updatedAt the form was opened with (update only); a different one is MASTER_STALE.
	ExpectUpdatedAt *string `json:"expectUpdatedAt,omitempty"`
}

// OperatorInput is operatorCreateSchema and operatorUpdateSchema after zod. PIN is never logged: json "-".
type OperatorInput struct {
	ID              string  `json:"id,omitempty"`
	Name            string  `json:"name"`
	EmployeeNo      *string `json:"employeeNo"`
	Crew            string  `json:"crew"`
	Role            string  `json:"role"`
	Title           *string `json:"title"`
	SimperNumber    *string `json:"simperNumber"`
	SimperPermits   *string `json:"simperPermits"`
	SimperExpiry    *string `json:"simperExpiry"`
	IsActive        bool    `json:"isActive"`
	PIN             *string `json:"-"`
	ExpectUpdatedAt *string `json:"expectUpdatedAt,omitempty"`
}

// DelayCodeInput is delayCodeCreateSchema and delayCodeUpdateSchema after zod; Code is empty for an update.
type DelayCodeInput struct {
	Code     string `json:"code,omitempty"`
	Category string `json:"category"`
	Name     string `json:"name"`
	Pinned   bool   `json:"pinned"`
	IsActive bool   `json:"isActive"`
}

// QuickMessageInput is quickMessageCreateSchema and quickMessageUpdateSchema after zod; Code is empty for an update.
type QuickMessageInput struct {
	Code     string `json:"code,omitempty"`
	Kind     string `json:"kind"`
	Text     string `json:"text"`
	Sort     int16  `json:"sort"`
	IsActive bool   `json:"isActive"`
}

// simper is the jsonb of operator.simper: `{ number, permits[], expiry }`.
type simper struct {
	Number  string   `json:"number"`
	Permits []string `json:"permits"`
	Expiry  *string  `json:"expiry"`
}

// simperOf is simperOf (master.repository.ts:188): nil without a number, else the permits split at commas, trimmed, the
// empty ones dropped.
func simperOf(o OperatorInput) *simper {
	if o.SimperNumber == nil || *o.SimperNumber == "" {
		return nil
	}
	permits := []string{}
	if o.SimperPermits != nil {
		for p := range strings.SplitSeq(*o.SimperPermits, permitSep) {
			if p = jsstr.Trim(p); p != "" {
				permits = append(permits, p)
			}
		}
	}
	return &simper{Number: *o.SimperNumber, Permits: permits, Expiry: o.SimperExpiry}
}

// devicesOf is devicesOf (master.repository.ts:126): an empty text is null.
func devicesOf(u UnitInput) map[string]*string {
	blank := func(s *string) *string {
		if s == nil || *s == "" {
			return nil
		}
		return s
	}
	return map[string]*string{
		deviceGPS: blank(u.GpsImei), deviceFuel: blank(u.FuelFlowMeter), deviceCam: blank(u.Dashcam), deviceTablet: blank(u.Tablet),
	}
}

// buildDatetimePattern is the regex of `z.iso.datetime({ offset: true })` of zod 4.6.7 (core/regexes.js): a valid
// calendar date, `T`, hh:mm:ss with optional fraction, then Z or an offset.
func buildDatetimePattern() string {
	const date = `(?:(?:\d\d[2468][048]|\d\d[13579][26]|\d\d0[48]|[02468][048]00|[13579][26]00)-02-29|` +
		`\d{4}-(?:(?:0[13578]|1[02])-(?:0[1-9]|[12]\d|3[01])|(?:0[469]|11)-(?:0[1-9]|[12]\d|30)|(?:02)-(?:0[1-9]|1\d|2[0-8])))`
	const hhmm = `(?:[01]\d|2[0-3]):[0-5]\d`
	return `^` + date + `T(?:` + hhmm + `:[0-5]\d(?:\.\d+)?(?:Z|([+-](?:[01]\d|2[0-3]):[0-5]\d)))$`
}
