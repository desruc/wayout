package api

import (
	"errors"
	"net/http"
	"time"
)

type timeRange struct {
	from         time.Time
	to           time.Time
	bucketLength time.Duration
}

type rangeLengths struct {
	length       time.Duration
	bucketLength time.Duration
}

const defaultSince = "24h"

var rangeLengthsBySince = map[string]rangeLengths{
	"1h":  {length: time.Hour, bucketLength: time.Minute},
	"24h": {length: 24 * time.Hour, bucketLength: 15 * time.Minute},
	"7d":  {length: 7 * 24 * time.Hour, bucketLength: time.Hour},
	"30d": {length: 30 * 24 * time.Hour, bucketLength: 6 * time.Hour},
}

var errUnknownSince = errors.New("since must be 1h, 24h, 7d or 30d")

func (endpoints endpoints) requestedRange(request *http.Request) (timeRange, error) {
	since := defaultSince
	if values, found := request.URL.Query()["since"]; found {
		if len(values) != 1 {
			return timeRange{}, errUnknownSince
		}
		since = values[0]
	}
	lengths, known := rangeLengthsBySince[since]
	if !known {
		return timeRange{}, errUnknownSince
	}
	to := endpoints.now().UTC().Truncate(time.Minute)
	return timeRange{from: to.Add(-lengths.length), to: to, bucketLength: lengths.bucketLength}, nil
}
