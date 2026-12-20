// Package baytype is the fixed list of service bay types (Release 14.3, LLD
// 12.11, R1). A job names the type of bay it needs (Catalogue) and a bay has one
// type (Booking); they compare the exact values, so the list lives here for both.
package baytype

import (
	commonv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/common/v1"
)

// Type is the kind of a bay. The empty Type means none: a job that needs no bay.
type Type string

// The bay types, as stored.
const (
	None       Type = ""
	Lift       Type = "lift"
	Alignment  Type = "alignment"
	Wash       Type = "wash"
	PaintBooth Type = "paint_booth"
	Inspection Type = "inspection"
)

// IsValid reports whether t is one of the five types; None is not one.
func (t Type) IsValid() bool {
	switch t {
	case Lift, Alignment, Wash, PaintBooth, Inspection:
		return true
	case None:
		return false
	default:
		return false
	}
}

// FromProto reads a bay type of the API. UNSPECIFIED is None; an unknown value
// is not valid and returns false.
func FromProto(v commonv1.BayType) (Type, bool) {
	switch v {
	case commonv1.BayType_BAY_TYPE_UNSPECIFIED:
		return None, true
	case commonv1.BayType_BAY_TYPE_LIFT:
		return Lift, true
	case commonv1.BayType_BAY_TYPE_ALIGNMENT:
		return Alignment, true
	case commonv1.BayType_BAY_TYPE_WASH:
		return Wash, true
	case commonv1.BayType_BAY_TYPE_PAINT_BOOTH:
		return PaintBooth, true
	case commonv1.BayType_BAY_TYPE_INSPECTION:
		return Inspection, true
	default:
		return None, false
	}
}

// ToProto is the API value of t; an unknown stored value is UNSPECIFIED.
func (t Type) ToProto() commonv1.BayType {
	switch t {
	case Lift:
		return commonv1.BayType_BAY_TYPE_LIFT
	case Alignment:
		return commonv1.BayType_BAY_TYPE_ALIGNMENT
	case Wash:
		return commonv1.BayType_BAY_TYPE_WASH
	case PaintBooth:
		return commonv1.BayType_BAY_TYPE_PAINT_BOOTH
	case Inspection:
		return commonv1.BayType_BAY_TYPE_INSPECTION
	case None:
		return commonv1.BayType_BAY_TYPE_UNSPECIFIED
	default:
		return commonv1.BayType_BAY_TYPE_UNSPECIFIED
	}
}
