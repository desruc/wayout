package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/desruc/wayout/internal/aggregate"
	"github.com/desruc/wayout/internal/store"
)

type containerTraffic struct {
	Container     string          `json:"container"`
	From          time.Time       `json:"from"`
	To            time.Time       `json:"to"`
	BucketSeconds int64           `json:"bucket_seconds"`
	Buckets       []trafficBucket `json:"buckets"`
}

type trafficBucket struct {
	Start            time.Time    `json:"start"`
	ReceivedBytes    *uint64      `json:"received_bytes"`
	TransmittedBytes *uint64      `json:"transmitted_bytes"`
	Tunnel           *tunnelBytes `json:"tunnel,omitempty"`
}

type tunnelBytes struct {
	ReceivedBytes    uint64 `json:"received_bytes"`
	TransmittedBytes uint64 `json:"transmitted_bytes"`
}

const unknownContainerMessage = "no container by that name has been recorded"

func (endpoints endpoints) serveTraffic(writer http.ResponseWriter, request *http.Request) {
	requestedRange, err := endpoints.requestedRange(request)
	if err != nil {
		endpoints.writeError(writer, http.StatusBadRequest, err.Error())
		return
	}
	containerName := request.PathValue("name")
	if containerName == aggregate.HostContainerName {
		endpoints.writeError(writer, http.StatusNotFound, unknownContainerMessage)
		return
	}

	storedBuckets, err := endpoints.store.ContainerTraffic(request.Context(), containerName, requestedRange.from, requestedRange.to, requestedRange.bucketLength)
	if errors.Is(err, store.ErrUnknownContainer) {
		endpoints.writeError(writer, http.StatusNotFound, unknownContainerMessage)
		return
	}
	if err != nil {
		endpoints.writeReadError(writer, err)
		return
	}

	response := containerTraffic{
		Container:     containerName,
		From:          requestedRange.from,
		To:            requestedRange.to,
		BucketSeconds: int64(requestedRange.bucketLength / time.Second),
		Buckets:       make([]trafficBucket, 0, len(storedBuckets)),
	}
	for _, storedBucket := range storedBuckets {
		bucket := trafficBucket{Start: storedBucket.Start}
		if traffic := storedBucket.Traffic; traffic != nil {
			bucket.ReceivedBytes, bucket.TransmittedBytes = &traffic.ReceivedBytes, &traffic.TransmittedBytes
			if traffic.Tunnel != nil {
				bucket.Tunnel = &tunnelBytes{ReceivedBytes: traffic.Tunnel.ReceivedBytes, TransmittedBytes: traffic.Tunnel.TransmittedBytes}
			}
		}
		response.Buckets = append(response.Buckets, bucket)
	}
	endpoints.writeJSON(writer, http.StatusOK, response)
}
