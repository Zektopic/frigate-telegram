package redis

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oldtyt/frigate-telegram/internal/config"
	"github.com/oldtyt/frigate-telegram/internal/log"
	redis "github.com/redis/go-redis/v9"
)

var (
	RedisKeyStateSendEvent string          = "FrigateTelegramStopSendEventMessage"
	RedisKeyStateMuteEvent string          = "FrigateTelegramMuteEventMessage"
	ctx                    context.Context = context.Background()
	conf                   *config.Config  = config.New()
)

// Circuit breaker for Redis — after consecutive failures, stop trusting Redis
// to prevent event spam when Redis is unreachable.
var (
	consecutiveRedisFailures int
	redisCircuitOpen         bool
	redisCircuitMu           sync.Mutex
)

const maxRedisFailures = 5

func recordRedisFailure() {
	redisCircuitMu.Lock()
	defer redisCircuitMu.Unlock()
	consecutiveRedisFailures++
	if consecutiveRedisFailures >= maxRedisFailures {
		redisCircuitOpen = true
		log.Error.Printf("Redis circuit breaker OPEN after %d consecutive failures", consecutiveRedisFailures)
	}
}

func recordRedisSuccess() {
	redisCircuitMu.Lock()
	defer redisCircuitMu.Unlock()
	if consecutiveRedisFailures > 0 {
		log.Info.Printf("Redis circuit breaker RESET (was %d failures)", consecutiveRedisFailures)
	}
	consecutiveRedisFailures = 0
	redisCircuitOpen = false
}

// IsRedisHealthy returns false if the circuit breaker is open (Redis is down).
func IsRedisHealthy() bool {
	redisCircuitMu.Lock()
	defer redisCircuitMu.Unlock()
	return !redisCircuitOpen
}

var rdb = redis.NewClient(&redis.Options{
	Addr:     conf.RedisAddr,
	Password: conf.RedisPassword, // no password set
	DB:       conf.RedisDB,       // use default DB
	Protocol: conf.RedisProtocol, // specify 2 for RESP 2 or 3 for RESP 3
})

// SetStateSendEvent controls whether event messages are sent.
// Pass true to stop sending, false to resume sending.
// Returns true on success, false if the Redis operation failed.
func SetStateSendEvent(stop bool) bool {
	if stop {
		err := rdb.Set(ctx, RedisKeyStateSendEvent, 1, 0).Err()
		if err != nil {
			log.Error.Println(err)
			recordRedisFailure()
			return false
		}
		recordRedisSuccess()
		return true
	} else {
		err := rdb.Del(ctx, RedisKeyStateSendEvent).Err()
		if err != nil {
			log.Error.Println("SetStateSendEvent: Redis Del error: " + err.Error())
			recordRedisFailure()
			return false
		}
		recordRedisSuccess()
		return true
	}
}

// GetStateSendEvent returns whether events are currently being sent.
// Returns true when events are being sent (key is not set).
// Returns false when events are stopped (key is set).
func GetStateSendEvent() bool {
	return !flagSet(RedisKeyStateSendEvent)
}

// IsSendEnabled is a clearer alias for GetStateSendEvent.
// Returns true when event sending is enabled.
func IsSendEnabled() bool {
	return GetStateSendEvent()
}

// Set state notify event msg in redis
func SetStateMuteEvent(mute bool) bool {
	if mute {
		err := rdb.Set(ctx, RedisKeyStateMuteEvent, 1, 0).Err()
		if err != nil {
			log.Error.Println(err)
			recordRedisFailure()
			return false
		}
		recordRedisSuccess()
		return true
	} else {
		err := rdb.Del(ctx, RedisKeyStateMuteEvent).Err()
		if err != nil {
			log.Error.Println("SetStateMuteEvent: Redis Del error: " + err.Error())
			recordRedisFailure()
			return false
		}
		recordRedisSuccess()
		return true
	}
}

// Get state send event msg from redis
func GetStateMuteEvent() bool {
	// mute = true - send mute event
	// mute = false - don't mute event msg
	return flagSet(RedisKeyStateMuteEvent)
}

// flagSet reports whether key exists. A missing key is a normal answer and
// counts as a success: while the circuit is open the main loop does nothing
// but read a flag, so this is what notices that Redis is back.
func flagSet(key string) bool {
	_, err := rdb.Get(ctx, key).Result()
	switch {
	case err == nil:
		recordRedisSuccess()
		return true
	case errors.Is(err, redis.Nil):
		recordRedisSuccess()
	default:
		log.Error.Println("Redis Get " + key + " error: " + err.Error())
		recordRedisFailure()
	}
	return false
}

// Values stored for an event. Older versions also wrote InProgress, for an
// event that was never sent, and InWork.
const (
	StateFinished   = "Finished"
	stateInProgress = "InProgress"
	statePhotoSent  = "PhotoSent:"
)

// EventState says what has already been sent for an event.
type EventState struct {
	// Done means nothing is left to send.
	Done bool
	// PhotoMessageID is the Telegram message holding the photo, or 0 if the
	// photo hasn't been sent on its own.
	PhotoMessageID int
}

func AddNewEvent(EventID string, State string, RedisTTL time.Duration) {
	err := rdb.Set(ctx, EventID, State, RedisTTL).Err()
	if err != nil {
		log.Error.Println(err)
		recordRedisFailure()
		return
	}
	recordRedisSuccess()
}

// AddPhotoSent records that the photo of an event was sent and the video still
// has to follow.
func AddPhotoSent(EventID string, messageID int, RedisTTL time.Duration) {
	AddNewEvent(EventID, statePhotoSent+strconv.Itoa(messageID), RedisTTL)
}

// GetEventState looks up an event. It runs for every polled event, so it uses
// a single GET: a missing key means the event is new. ok is false when Redis
// can't be asked, in which case the event must not be sent.
func GetEventState(EventID string) (state EventState, ok bool) {
	val, err := rdb.Get(ctx, EventID).Result()
	if errors.Is(err, redis.Nil) {
		recordRedisSuccess()
		return EventState{}, true
	}
	if err != nil {
		log.Error.Println("GetEventState: Redis Get error: " + err.Error())
		recordRedisFailure()
		return EventState{}, false
	}
	recordRedisSuccess()
	if id, found := strings.CutPrefix(val, statePhotoSent); found {
		if messageID, err := strconv.Atoi(id); err == nil {
			return EventState{PhotoMessageID: messageID}, true
		}
	}
	return EventState{Done: val != stateInProgress}, true
}

// CheckEvent reports whether nothing has been sent for an event yet.
func CheckEvent(EventID string) bool {
	state, ok := GetEventState(EventID)
	return ok && !state.Done && state.PhotoMessageID == 0
}

// SetCooldown starts a cooldown. A duration of 0 does nothing.
func SetCooldown(key string, d time.Duration) {
	if d > 0 {
		AddNewEvent(key, "1", d)
	}
}

// InCooldown reports whether a cooldown is running.
func InCooldown(key string) bool {
	return flagSet(key)
}

// CountInHour adds one to the counter of an hour.
func CountInHour(key string) {
	pipe := rdb.TxPipeline()
	pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, 2*time.Hour)
	if _, err := pipe.Exec(ctx); err != nil {
		log.Error.Println("CountInHour: " + err.Error())
		recordRedisFailure()
		return
	}
	recordRedisSuccess()
}

// HourCount returns the counter of an hour.
func HourCount(key string) int {
	count, err := rdb.Get(ctx, key).Int()
	if err != nil && !errors.Is(err, redis.Nil) {
		log.Error.Println("HourCount: " + err.Error())
		recordRedisFailure()
		return 0
	}
	recordRedisSuccess()
	return count
}

// UseClient replaces the Redis client, so tests can run against another server.
func UseClient(client *redis.Client) (restore func()) {
	old := rdb
	rdb = client
	return func() {
		rdb = old
		recordRedisSuccess()
	}
}
