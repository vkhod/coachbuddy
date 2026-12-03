package handlers

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"time"
)

// Rate limits (Phase 5 step 6), counted in Redis by the store.
type rateLimit struct {
	name   string
	max    int
	window time.Duration
}

var (
	// loginLimit: failed sign-ins (and sign-ups with a bad invite code) per
	// client address. A sign-in that succeeds is not counted.
	loginLimit = rateLimit{name: "login", max: 10, window: 15 * time.Minute}
	// buildLimit: new plans and plan changes (regenerate) per coach; both
	// call the models. Restoring a version calls no model and is not counted.
	buildLimit = rateLimit{name: "build", max: 20, window: time.Hour}
)

// takeRateSlot counts this request against lim for subject. When the limit is
// reached it answers 429 with Retry-After and the message msg(wait) itself.
// When Redis cannot be asked it answers 503: the gateway does not serve
// without its databases, limits included. The returned func gives the slot
// back, for a request that turns out not to count; it is safe to call once.
func (h *APIHandler) takeRateSlot(w http.ResponseWriter, r *http.Request, lim rateLimit, subject string, msg func(wait string) string) (func(), bool) {
	slot, wait, err := h.Store.TakeRateSlot(r.Context(), lim.name, subject, lim.max, lim.window, time.Now())
	if err != nil {
		log.Printf("[gateway] rate limit %s: %v", lim.name, err)
		writeError(w, http.StatusServiceUnavailable, "The server cannot check its limits right now. Try again in a minute.")
		return nil, false
	}
	if slot == "" {
		secs := int((wait + time.Second - 1) / time.Second)
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeError(w, http.StatusTooManyRequests, msg(waitText(wait)))
		return nil, false
	}
	returned := false
	return func() {
		if returned {
			return
		}
		returned = true
		if err := h.Store.ReturnRateSlot(context.WithoutCancel(r.Context()), lim.name, subject, slot); err != nil {
			log.Printf("[gateway] rate limit %s: slot not given back: %v", lim.name, err)
		}
	}, true
}

// waitText rounds a wait up to whole minutes: "1 minute", "14 minutes".
func waitText(d time.Duration) string {
	m := int((d + time.Minute - 1) / time.Minute)
	if m <= 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", m)
}

// takeLoginSlot counts a sign-in or sign-up attempt from the client's address.
func (h *APIHandler) takeLoginSlot(w http.ResponseWriter, r *http.Request) (func(), bool) {
	return h.takeRateSlot(w, r, loginLimit, h.clientKey(r), func(wait string) string {
		return fmt.Sprintf("Too many failed sign-in attempts from this network. Try again in %s.", wait)
	})
}

// takeBuildSlot counts a new plan or a plan change for the coach.
func (h *APIHandler) takeBuildSlot(w http.ResponseWriter, r *http.Request, coachID string) (func(), bool) {
	return h.takeRateSlot(w, r, buildLimit, coachID, func(wait string) string {
		return fmt.Sprintf("You have built or changed %d plans in the last hour, the most allowed. Try again in %s.", buildLimit.max, wait)
	})
}

// clientKey is the client's address for the login limit: ClientIP when set
// (main sets it from TRUSTED_PROXIES), otherwise the connection's address.
func (h *APIHandler) clientKey(r *http.Request) string {
	if h.ClientIP != nil {
		return h.ClientIP(r)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
