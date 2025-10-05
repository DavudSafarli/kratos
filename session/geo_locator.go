// Copyright © 2023 Ory Corp
// SPDX-License-Identifier: Apache-2.0

package session

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/hashicorp/go-retryablehttp"
	"github.com/pkg/errors"

	"github.com/ory/kratos/x"
	"github.com/ory/x/otelx"
)

type GeoLocatorProvider interface {
	GeoLocator() GeoLocator
}

type GeoLocation struct {
	Latitude  float64
	Longitude float64
	Country   string
	City      string
}

type GeoLocator interface {
	FromIP(ctx context.Context, ip string) (*GeoLocation, error)
}

// IpInfoGeoLocator resolves IPs using an external web API (ipinfo.io)
type (
	IpInfoGeoLocator struct {
		Token string

		d ipInfoDependencies
	}
	ipInfoDependencies interface {
		x.TracingProvider
		x.LoggingProvider
		x.HTTPClientProvider
	}
)

// ipinfo API response structure
type ipinfoResponse struct {
	City    string `json:"city"`
	Country string `json:"country"`
	Loc     string `json:"loc"`
}

func NewAPIGeoLocator(token string, d ipInfoDependencies) *IpInfoGeoLocator {
	return &IpInfoGeoLocator{
		Token: token,
		d:     d,
	}
}

// FromIP looks up the IP using ipinfo.io
func (c *IpInfoGeoLocator) FromIP(ctx context.Context, ip string) (geol *GeoLocation, err error) {
	ctx, span := c.d.Tracer(ctx).Tracer().Start(ctx, "session.IpInfoGeoLocator.FromIP")
	defer otelx.End(span, &err)

	url := fmt.Sprintf("https://ipinfo.io/%s/json?token=%s", ip, c.Token)
	client := c.d.HTTPClient(ctx)
	req, err := retryablehttp.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, errors.WithStack(err)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("ipinfo API error: %s", resp.Status)
	}

	dec := json.NewDecoder(io.LimitReader(resp.Body, 4*1024)) // limit the response body to 4KB
	var info ipinfoResponse
	if err := dec.Decode(&info); err != nil {
		return nil, errors.WithStack(err)
	}

	// "loc" field is a string like "37.3860,-122.0838". parse it to lat/lon
	var lat, lon float64
	if _, err := fmt.Sscanf(info.Loc, "%f,%f", &lat, &lon); err != nil {
		return nil, errors.WithStack(err)
	}

	return &GeoLocation{
		Latitude:  lat,
		Longitude: lon,
		Country:   info.Country,
		City:      info.City,
	}, nil
}
