package redis

import (
	"os"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	redis "github.com/redis/go-redis/v9"

	"github.com/oldtyt/frigate-telegram/internal/log"
)

func TestMain(m *testing.M) {
	log.LogFunc()
	os.Exit(m.Run())
}

// useServer points the package at an in-memory Redis.
func useServer(t *testing.T) *miniredis.Miniredis {
	server := miniredis.RunT(t)
	t.Cleanup(UseClient(redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})))
	return server
}

// While the circuit is open the main loop only calls GetStateSendEvent, so
// that call alone has to notice that Redis is back.
func TestCircuitClosesWhenRedisRecovers(t *testing.T) {
	server := useServer(t)

	server.SetError("LOADING Redis is loading the dataset in memory")
	for i := 0; i < maxRedisFailures; i++ {
		CheckEvent("1")
	}
	if IsRedisHealthy() {
		t.Fatal("circuit should be open after repeated failures")
	}

	server.SetError("")
	if !GetStateSendEvent() {
		t.Error("sending should be enabled")
	}
	if !IsRedisHealthy() {
		t.Error("circuit should close once Redis answers again")
	}
}

func TestEventState(t *testing.T) {
	useServer(t)
	if !CheckEvent("1") {
		t.Error("unknown event should be sent")
	}
	AddNewEvent("1", StateFinished, time.Minute)
	if CheckEvent("1") {
		t.Error("finished event should be skipped")
	}

	AddPhotoSent("2", 42, time.Minute)
	if state, ok := GetEventState("2"); !ok || state.Done || state.PhotoMessageID != 42 {
		t.Errorf("photo sent: got %+v, %v", state, ok)
	}
	if CheckEvent("2") {
		t.Error("an event with its photo sent must not start over")
	}

	// Written by older versions.
	AddNewEvent("3", "InProgress", time.Minute)
	if !CheckEvent("3") {
		t.Error("InProgress should be sent")
	}
}
