package handler

import (
	"math"
	"time"

	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/converter"
)

// timeOf reads a request timestamp; a missing one is the zero time, which the
// use case refuses as required (AsTime of nil would be the Unix epoch).
func timeOf(ts *timestamppb.Timestamp) time.Time {
	if ts == nil {
		return time.Time{}
	}

	return ts.AsTime()
}

func toTimestamp(t time.Time) *timestamppb.Timestamp { return converter.TimeToProto(t) }

func toInt32(n int) int32 {
	return int32(min(max(n, math.MinInt32), math.MaxInt32))
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

var weekdays = map[time.Weekday]bookingv1.Weekday{
	time.Monday:    bookingv1.Weekday_WEEKDAY_MONDAY,
	time.Tuesday:   bookingv1.Weekday_WEEKDAY_TUESDAY,
	time.Wednesday: bookingv1.Weekday_WEEKDAY_WEDNESDAY,
	time.Thursday:  bookingv1.Weekday_WEEKDAY_THURSDAY,
	time.Friday:    bookingv1.Weekday_WEEKDAY_FRIDAY,
	time.Saturday:  bookingv1.Weekday_WEEKDAY_SATURDAY,
	time.Sunday:    bookingv1.Weekday_WEEKDAY_SUNDAY,
}

// settingsToProto maps the settings in the order of the week, Monday first.
func settingsToProto(s domain.Settings, timezone string) *bookingv1.BookingSettings {
	out := &bookingv1.BookingSettings{
		Enabled: &s.Enabled, Slug: s.Slug, SlotMinutes: toInt32(s.SlotMinutes), CapacityPerSlot: toInt32(s.CapacityPerSlot),
		MinLeadMinutes: new(toInt32(s.MinLeadMinutes)), MaxAdvanceDays: toInt32(s.MaxAdvanceDays),
		CancelWindowMinutes: new(toInt32(s.CancelWindowMinutes)), AutoConfirm: &s.AutoConfirm,
		ManualAfterNoShows: &s.ManualAfterNoShows, Timezone: timezone, ShowReferencePrices: &s.ShowReferencePrices,
	}

	for iso := 1; iso <= 7; iso++ {
		day := domain.FromISOWeekday(iso)

		ranges := s.WorkingHours[day]
		if len(ranges) == 0 {
			continue
		}

		wd := &bookingv1.WorkingDay{Weekday: weekdays[day]}
		for _, r := range ranges {
			wd.Ranges = append(wd.Ranges, &bookingv1.TimeRange{Start: domain.FormatClock(r.Start), End: domain.FormatClock(r.End)})
		}

		out.WorkingHours = append(out.WorkingHours, wd)
	}

	return out
}

// workingHoursFromProto reads the hours of a request; a weekday given twice, an
// unknown weekday or a time that is no HH:MM is refused.
func workingHoursFromProto(in []*bookingv1.WorkingDay) (domain.WorkingHours, error) {
	out := domain.WorkingHours{}

	for _, wd := range in {
		day, ok := weekdayFromProto(wd.GetWeekday())
		if !ok {
			return nil, apperror.Validation("settings.workingHours", apperror.IssueInvalid, "weekday is MONDAY to SUNDAY")
		}

		if _, dup := out[day]; dup {
			return nil, apperror.Validation("settings.workingHours", apperror.IssueInvalid, "a weekday is listed once")
		}

		ranges := make([]domain.TimeRange, 0, len(wd.GetRanges()))

		for _, r := range wd.GetRanges() {
			start, err := domain.ParseClock(r.GetStart())
			if err != nil {
				return nil, apperror.Validation("settings.workingHours", apperror.IssueInvalid, err.Error())
			}

			end, err := domain.ParseClock(r.GetEnd())
			if err != nil {
				return nil, apperror.Validation("settings.workingHours", apperror.IssueInvalid, err.Error())
			}

			ranges = append(ranges, domain.TimeRange{Start: start, End: end})
		}

		out[day] = ranges
	}

	return out, nil
}

func weekdayFromProto(w bookingv1.Weekday) (time.Weekday, bool) {
	for day, p := range weekdays {
		if p == w {
			return day, true
		}
	}

	return 0, false
}

func blockedToProto(p *domain.BlockedPeriod) *bookingv1.BlockedPeriod {
	return &bookingv1.BlockedPeriod{
		Id: p.ID, GarageId: p.GarageID, StartsAt: converter.TimeToProto(p.StartsAt), EndsAt: converter.TimeToProto(p.EndsAt),
		Reason: p.Reason, CreatedAt: converter.TimeToProto(p.CreatedAt), UpdatedAt: converter.TimeToProto(p.UpdatedAt),
	}
}

var statuses = map[domain.Status]bookingv1.BookingStatus{
	domain.StatusPendingVerification: bookingv1.BookingStatus_BOOKING_STATUS_PENDING_VERIFICATION,
	domain.StatusRequested:           bookingv1.BookingStatus_BOOKING_STATUS_REQUESTED,
	domain.StatusConfirmed:           bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED,
	domain.StatusRejected:            bookingv1.BookingStatus_BOOKING_STATUS_REJECTED,
	domain.StatusArrived:             bookingv1.BookingStatus_BOOKING_STATUS_ARRIVED,
	domain.StatusConverted:           bookingv1.BookingStatus_BOOKING_STATUS_CONVERTED,
	domain.StatusCancelled:           bookingv1.BookingStatus_BOOKING_STATUS_CANCELLED,
	domain.StatusNoShow:              bookingv1.BookingStatus_BOOKING_STATUS_NO_SHOW,
}

// statusFromProto maps a status filter; unspecified is no filter.
func statusFromProto(s bookingv1.BookingStatus) (domain.Status, bool) {
	if s == bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED {
		return "", true
	}

	for d, p := range statuses {
		if p == s {
			return d, true
		}
	}

	return "", false
}

var sources = map[domain.Source]bookingv1.BookingSource{
	domain.SourcePublic: bookingv1.BookingSource_BOOKING_SOURCE_PUBLIC,
	domain.SourceStaff:  bookingv1.BookingSource_BOOKING_SOURCE_STAFF,
	domain.SourceApp:    bookingv1.BookingSource_BOOKING_SOURCE_APP,
}

// documentTypes names the document of an enum value; an unspecified one is the
// empty string, which the use case refuses.
var documentTypes = map[bookingv1.BookingDocumentType]string{
	bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_QUOTE:        domain.DocumentQuote,
	bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_REPAIR_ORDER: domain.DocumentRepairOrder,
}

func documentTypeToProto(t string) bookingv1.BookingDocumentType {
	for p, name := range documentTypes {
		if name == t {
			return p
		}
	}

	return bookingv1.BookingDocumentType_BOOKING_DOCUMENT_TYPE_UNSPECIFIED
}

func visitToProto(v *usecase.Visit) *bookingv1.BookingVisit {
	if v == nil {
		return nil
	}

	return &bookingv1.BookingVisit{DocumentType: documentTypeToProto(v.Document.Type), DocumentId: v.Document.ID, Status: v.Status}
}

func bookingToProto(v usecase.BookingView) *bookingv1.Booking {
	b := v.Booking

	return &bookingv1.Booking{
		Id: b.ID, GarageId: b.GarageID, Status: statuses[b.Status], Source: sources[b.Source],
		StartsAt: converter.TimeToProto(b.StartsAt), EndsAt: converter.TimeToProto(b.EndsAt),
		CustomerId: derefString(b.CustomerID), VehicleId: derefString(b.VehicleID), ContactName: b.ContactName,
		ContactEmail: derefString(b.ContactEmail), ContactPhone: derefString(b.ContactPhone), VehiclePlate: b.VehiclePlate,
		JobIds: b.JobIDs, Description: b.Description, HoldExpiresAt: converter.TimePtrToProto(b.HoldExpiresAt), Locale: b.Locale,
		ConfirmedAt: converter.TimePtrToProto(b.ConfirmedAt), ArrivedAt: converter.TimePtrToProto(b.ArrivedAt),
		RescheduledAt: converter.TimePtrToProto(b.RescheduledAt), ReminderSentAt: converter.TimePtrToProto(b.ReminderSentAt),
		CancelledBy: derefString(b.CancelledBy), StatusReason: derefString(b.StatusReason),
		ConvertedToType: derefString(b.ConvertedToType), ConvertedToId: derefString(b.ConvertedToID),
		OutsideWorkingHours: v.OutsideWorkingHours, ReminderChannel: b.ReminderChannel(),
		PhoneConflictCustomerId: derefString(b.PhoneConflictCustomerID), CustomerDeactivated: v.CustomerDeactivated,
		PhotoFileIds: v.PhotoFileIDs, Visit: visitToProto(v.Visit),
		BayId: derefString(b.BayID), TechnicianId: derefString(b.TechnicianID),
		CreatedAt: converter.TimeToProto(b.CreatedAt), UpdatedAt: converter.TimeToProto(b.UpdatedAt),
	}
}

func bookableJobsToProto(jobs []usecase.BookableJob) []*bookingv1.BookableJob {
	out := make([]*bookingv1.BookableJob, 0, len(jobs))

	for _, j := range jobs {
		out = append(out, &bookingv1.BookableJob{
			Id: j.ID, Name: j.Name, Category: j.Category, DurationMinutes: toInt32(j.DurationMinutes), LaborPrice: j.LaborPrice,
			BayType: j.BayType.ToProto(),
		})
	}

	return out
}
