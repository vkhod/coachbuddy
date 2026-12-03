package store

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Rate limits (Phase 5 step 6) are sliding windows in Redis: one sorted set
// per limit and subject (an IP address, a coach), holding one entry per
// counted request, scored by its time in milliseconds. A request is allowed
// while fewer than max entries are younger than the window. The check and
// the new entry happen in one script, so requests that arrive together
// cannot pass the limit between them. The set expires one window after its
// newest entry, so nothing is left behind.

const rateKeyPrefix = "cb:rate:"

// takeRateSlot: KEYS[1] the set; ARGV now (ms), window (ms), max, entry id.
// Answers {1, 0} when the entry was added, or {0, ms until the oldest entry
// leaves the window} when the limit is reached.
var takeRateSlot = redis.NewScript(`
local now = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local max = tonumber(ARGV[3])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - window)
if redis.call('ZCARD', KEYS[1]) >= max then
  local oldest = redis.call('ZRANGE', KEYS[1], 0, 0, 'WITHSCORES')
  return {0, tonumber(oldest[2]) + window - now}
end
redis.call('ZADD', KEYS[1], now, ARGV[4])
redis.call('PEXPIRE', KEYS[1], window)
return {1, 0}
`)

// TakeRateSlot counts one request against a limit of max per window for
// subject under name ("login", "build"). It answers the slot's id to give it
// back with ReturnRateSlot, or an empty id and how long until a place frees
// up when the limit is reached.
func (ds *DataStore) TakeRateSlot(ctx context.Context, name, subject string, max int, window time.Duration, now time.Time) (string, time.Duration, error) {
	slot := uuid.NewString()
	res, err := takeRateSlot.Run(ctx, ds.redis, []string{rateKey(name, subject)},
		now.UnixMilli(), window.Milliseconds(), max, slot).Int64Slice()
	if err != nil {
		return "", 0, fmt.Errorf("redis: rate limit %s: %w", name, err)
	}
	if len(res) != 2 {
		return "", 0, fmt.Errorf("redis: rate limit %s: unexpected answer %v", name, res)
	}
	if res[0] == 1 {
		return slot, 0, nil
	}
	wait := time.Duration(res[1]) * time.Millisecond
	if wait <= 0 {
		wait = time.Millisecond
	}
	return "", wait, nil
}

// ReturnRateSlot removes a counted request again, for a request that turned
// out not to count (a sign-in that succeeded, a plan that could not start).
func (ds *DataStore) ReturnRateSlot(ctx context.Context, name, subject, slot string) error {
	if err := ds.redis.ZRem(ctx, rateKey(name, subject), slot).Err(); err != nil {
		return fmt.Errorf("redis: rate limit %s: %w", name, err)
	}
	return nil
}

func rateKey(name, subject string) string {
	return rateKeyPrefix + name + ":" + subject
}
