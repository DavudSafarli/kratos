package session

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/ory/kratos/driver/config"
	"github.com/ory/kratos/identity"
	"github.com/ory/kratos/x"
	"github.com/ory/x/otelx"
	"github.com/ory/x/pointerx"
)

type ImpossibleTravelDetectorProvider interface {
	ImpossibleTravelDetector() ImpossibleTravelDetector
}

var ErrNoIpAddressFound = errors.New("no IP address found for Session")

type ImpossibleTravelDetector interface {
	// SaveAndCheck is expected to be called upon successful logins.
	// It checks if the Impossible Travel occured.
	// Definitely needs a better name.
	//
	// todo: API of the interface might change. `Save` can be moved to at the time of Session#Activate or #Upsert.
	// Deeper knowledge of other flows(Registration) are necessary to make the decision.
	// This API helps with keeping the touch points minimal - 1 call after successful Login.
	SaveAndCheck(ctx context.Context, i *identity.Identity, currentSession *Session) (bool, error)
}

type impossibleTravelDependencies interface {
	config.Provider
	x.LoggingProvider
	x.TracingProvider
	SessionLocationPersisterProvider
	GeoLocatorProvider
}

const (
	// impossibleTravelLookbackPeriod defines the window for comparing past session locations.
	// We use 2 days as it’s reasonable to assume that someone can travel anywhere within 2 days time.
	impossibleTravelLookbackPeriod = 48 * time.Hour

	// impossibleTravelLocationTTL defines how long to store a location entry.
	// 2x Lookback period
	impossibleTravelLocationTTL = 96 * time.Hour
)

type ImpossibleTravelDetective struct {
	r impossibleTravelDependencies
}

func NewImpossibleTravelDetective(r impossibleTravelDependencies) *ImpossibleTravelDetective {
	return &ImpossibleTravelDetective{r: r}
}

// SaveAndCheck uses the Haversine formula to compare the current login
// with past session locations and checks if travel between them
// was possible within the given time.
func (d *ImpossibleTravelDetective) SaveAndCheck(
	ctx context.Context,
	i *identity.Identity,
	currentSession *Session,
) (b bool, err error) {
	ctx, span := d.r.Tracer(ctx).Tracer().Start(ctx, "session.ImpossibleTravelDetector.Check")
	defer otelx.End(span, &err)

	config := d.r.Config()

	strictness := config.SecurityImpossibleTravelStrictness(ctx)

	// todo: play around with these values, check industry standarts
	var maxSpeedKmH float64 = 0
	switch strictness {
	case "strict":
		maxSpeedKmH = 1000
	default:
		maxSpeedKmH = 800
	}

	// todo: alternatively, take the http.Request object, and check for the CF headers again
	// todo: understand why Session can have more than 1 Device attached to it.
	if len(currentSession.Devices) == 0 || pointerx.Deref(currentSession.Devices[0].IPAddress) == "" {
		return false, ErrNoIpAddressFound
	}

	ip := pointerx.Deref(currentSession.Devices[0].IPAddress)

	geoLocation, err := d.r.GeoLocator().FromIP(ctx, ip)
	if err != nil {
		d.r.Logger().WithError(err).Debug("Failed to resolve IP to location")
		return false, err
	}

	currentTime := currentSession.IssuedAt

	// Retrieve recent login locations from LocationPersister
	recentLocations, err := d.r.SessionLocationPersister().ListLocationsByIdentity(ctx, i.ID, impossibleTravelLookbackPeriod)
	if err != nil {
		d.r.Logger().WithError(err).Warn("Failed to retrieve location history")
		return false, err
	}

	// Compare current location with every past location;
	for _, pastLocation := range recentLocations {
		timeDelta := currentTime.Sub(pastLocation.Timestamp)

		distanceKm := haversineDistance(
			pastLocation.Latitude,
			pastLocation.Longitude,
			geoLocation.Latitude,
			geoLocation.Longitude,
		)

		// Calculate required speed to travel this distance
		timeDeltaHours := timeDelta.Hours()
		requiredSpeedKmH := distanceKm / timeDeltaHours

		if requiredSpeedKmH > maxSpeedKmH {
			// todo: consider span.AddEvent
			d.r.Logger().
				WithField("identity_id", i.ID).
				WithField("from_city", pastLocation.City).
				WithField("from_country", pastLocation.Country).
				WithField("to_city", geoLocation.City).
				WithField("to_country", geoLocation.Country).
				WithField("distance_km", distanceKm).
				WithField("time_delta_hours", timeDeltaHours).
				WithField("required_speed_kmh", requiredSpeedKmH).
				Warn("Impossible travel detected")

			return true, nil
		}
	}

	locationEntry := LocationEntry{
		IdentityID: i.ID,
		Timestamp:  currentTime,
		Latitude:   geoLocation.Latitude,
		Longitude:  geoLocation.Longitude,
		Country:    geoLocation.Country,
		City:       geoLocation.City,
	}

	if err := d.r.SessionLocationPersister().CreateLocation(ctx, locationEntry, impossibleTravelLocationTTL); err != nil {
		d.r.Logger().WithError(err).Warn("Failed to store location")
	}

	return false, nil
}

// haversineDistance calculates the distance between two points on Earth in kilometers
// todo: this is a copy-paste from internet; verify this when I have more time
func haversineDistance(lat1, lon1, lat2, lon2 float64) float64 {
	const earthRadiusKm = 6371.0

	// Convert to radians
	lat1Rad := lat1 * math.Pi / 180
	lat2Rad := lat2 * math.Pi / 180
	deltaLat := (lat2 - lat1) * math.Pi / 180
	deltaLon := (lon2 - lon1) * math.Pi / 180

	// Haversine formula
	a := math.Sin(deltaLat/2)*math.Sin(deltaLat/2) +
		math.Cos(lat1Rad)*math.Cos(lat2Rad)*
			math.Sin(deltaLon/2)*math.Sin(deltaLon/2)
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))

	return earthRadiusKm * c
}
