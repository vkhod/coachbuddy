package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/coachbuddy/gateway-go/internal/models"
	"github.com/coachbuddy/gateway-go/internal/store"
)

// resolveRouting finds the keys for a model call, or answers the request
// itself: 400 when the coach has no usable key (and no lent key applies), 500
// for a database error. action completes "Add an AI key in Settings before ...".
func (h *APIHandler) resolveRouting(w http.ResponseWriter, r *http.Request, coachID, action string) (map[string]models.EphemeralAgentRoute, bool, bool) {
	routes, lent, err := h.Store.RoutingFor(r.Context(), coachID)
	switch {
	case errors.Is(err, store.ErrNoKey):
		writeError(w, http.StatusBadRequest, "Add an AI key in Settings before "+action+".")
		return nil, false, false
	case errors.Is(err, store.ErrKeyUnusable):
		writeError(w, http.StatusBadRequest, "Cannot go on "+action+": "+err.Error()+".")
		return nil, false, false
	case err != nil:
		writeStoreError(w, "resolve AI keys", err)
		return nil, false, false
	}
	return routes, lent, true
}

// takeLentPlan counts a new plan on the lent key, or answers 429 at the
// month's cap with what to do next.
func (h *APIHandler) takeLentPlan(w http.ResponseWriter, r *http.Request, coachID string, now time.Time) bool {
	_, err := h.Store.TakeLentPlan(r.Context(), coachID, now)
	if err == nil {
		return true
	}
	if !errors.Is(err, store.ErrLentCapReached) {
		writeStoreError(w, "count lent plan", err)
		return false
	}
	msg := "You have used all of this month's plans on the shared key. Add your own AI key in Settings to keep going."
	if st, serr := h.Store.LentStatus(r.Context(), coachID, now); serr == nil && st != nil {
		resets, _ := time.Parse("2006-01-02", st.ResetsOn)
		msg = fmt.Sprintf("You have used all %d plans this month on the shared key. Add your own AI key in Settings to keep going, or wait until %s.",
			st.MonthlyPlans, resets.Format("2 January"))
	}
	writeError(w, http.StatusTooManyRequests, msg)
	return false
}
