package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coachbuddy/gateway-go/internal/modelcatalog"
	"github.com/coachbuddy/gateway-go/internal/models"
	"github.com/coachbuddy/gateway-go/internal/store"
)

// fakeStore is an in-memory Store for handler tests only. Setting fail makes
// every storage call return that error, to test how handlers report a
// database failure. pingErrs sets the result of Ping per database.
type fakeStore struct {
	mu          sync.Mutex
	plans       map[string]map[string]interface{}
	images      map[string]*models.PlanImage
	runs        map[string]*models.AgentRuns
	revisions   map[string]map[int]*models.PlanRevision
	links       map[string]*models.SharedLink
	events      map[string][]string
	subscribers map[string][]chan string
	routes      map[string]models.EphemeralAgentRoute
	savedKeys   map[string]string // provider -> key saved through SaveAPIKey
	routingErr  error             // RoutingFor fails with it (store.ErrNoKey, ...)
	lentOn      bool              // RoutingFor answers with the lent key
	lentCap     int
	lentUsed    map[string]int    // coach -> lent plans this month
	invites     map[string]bool   // open invite codes
	coaches     map[string]bool   // registered emails
	passwords   map[string]string // email -> password, for AuthenticateCoach
	fail        error
	pingErrs    map[string]error
	// Errors for a single call, to fail one step while the others work.
	createPlanErr error
	savePlanErr   error
	eventsErr     error
	// savedPlans records every SavePlan, to check progress was stored.
	savedPlans []map[string]interface{}
	// Rate limits: the counted requests per "name:subject" (slot -> time),
	// and an error for TakeRateSlot (Redis down).
	rateSlots map[string]map[string]time.Time
	rateErr   error
	rateSeq   int
}

var _ Store = (*fakeStore)(nil)
var _ Store = (*store.DataStore)(nil)

func newFakeStore() *fakeStore {
	return &fakeStore{
		plans:       map[string]map[string]interface{}{},
		images:      map[string]*models.PlanImage{},
		runs:        map[string]*models.AgentRuns{},
		revisions:   map[string]map[int]*models.PlanRevision{},
		links:       map[string]*models.SharedLink{},
		events:      map[string][]string{},
		subscribers: map[string][]chan string{},
		routes: map[string]models.EphemeralAgentRoute{
			"global": {Provider: "gemini", APIKey: "test-key", Model: modelcatalog.Embedded().Default().ID},
		},
		pingErrs:  map[string]error{},
		invites:   map[string]bool{},
		savedKeys: map[string]string{},
		lentUsed:  map[string]int{},
		coaches:   map[string]bool{},
		rateSlots: map[string]map[string]time.Time{},
		passwords: map[string]string{},
	}
}

// TakeRateSlot is the same sliding window as the Redis script, in memory.
func (f *fakeStore) TakeRateSlot(_ context.Context, name, subject string, max int, window time.Duration, now time.Time) (string, time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rateErr != nil {
		return "", 0, f.rateErr
	}
	key := name + ":" + subject
	slots := f.rateSlots[key]
	if slots == nil {
		slots = map[string]time.Time{}
		f.rateSlots[key] = slots
	}
	var oldest time.Time
	for id, at := range slots {
		if !at.After(now.Add(-window)) {
			delete(slots, id)
			continue
		}
		if oldest.IsZero() || at.Before(oldest) {
			oldest = at
		}
	}
	if len(slots) >= max {
		return "", oldest.Add(window).Sub(now), nil
	}
	f.rateSeq++
	id := fmt.Sprintf("slot-%d", f.rateSeq)
	slots[id] = now
	return id, 0, nil
}

func (f *fakeStore) ReturnRateSlot(_ context.Context, name, subject, slot string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.rateSlots[name+":"+subject], slot)
	return nil
}

// rateCount is how many requests are counted for name and subject.
func (f *fakeStore) rateCount(name, subject string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.rateSlots[name+":"+subject])
}

var errNotInFake = errors.New("not implemented in fakeStore")

func (f *fakeStore) Ping(context.Context) map[string]error {
	out := map[string]error{"postgres": nil, "mongodb": nil, "redis": nil}
	for k, v := range f.pingErrs {
		out[k] = v
	}
	return out
}

// RegisterCoach accepts the codes in f.invites once each; f.fail fails it.
func (f *fakeStore) RegisterCoach(_ context.Context, code, email, _, displayName, boxName string, dur int) (*models.Coach, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	if !f.invites[code] {
		return nil, store.ErrInviteInvalid
	}
	if f.coaches[email] {
		return nil, store.ErrEmailTaken
	}
	f.invites[code] = false
	f.coaches[email] = true
	return &models.Coach{ID: "coach-" + email, Email: email, DisplayName: displayName, BoxName: boxName, DefaultClassDurationMin: dur}, nil
}

// AuthenticateCoach accepts the email and password pairs in f.passwords;
// f.fail fails it.
func (f *fakeStore) AuthenticateCoach(_ context.Context, email, password string) (*models.Coach, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	if pw, ok := f.passwords[email]; !ok || pw != password {
		return nil, store.ErrInvalidCredentials
	}
	return &models.Coach{ID: "coach-" + email, Email: email}, nil
}
func (f *fakeStore) GetCoach(context.Context, string) (*models.Coach, error) {
	return nil, errNotInFake
}
func (f *fakeStore) UpdateCoachProfile(context.Context, string, string, string, int) (*models.Coach, error) {
	return nil, errNotInFake
}

// SaveAPIKey records the key in f.savedKeys (provider -> key); f.fail fails it.
func (f *fakeStore) SaveAPIKey(_ context.Context, coachID, provider, key string, primary bool) (*models.LLMAPIKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	f.savedKeys[provider] = key
	return &models.LLMAPIKey{ID: "key-" + provider, CoachID: coachID, Provider: provider, IsPrimary: primary}, nil
}

// ListAPIKeys lists the keys saved through SaveAPIKey.
func (f *fakeStore) ListAPIKeys(_ context.Context, coachID string) ([]*models.LLMAPIKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	var out []*models.LLMAPIKey
	for p := range f.savedKeys {
		out = append(out, &models.LLMAPIKey{ID: "key-" + p, CoachID: coachID, Provider: p})
	}
	return out, nil
}
func (f *fakeStore) DeleteAPIKey(context.Context, string, string) error { return errNotInFake }
func (f *fakeStore) GetAgentPrefs(context.Context, string) ([]*models.AgentModelPref, error) {
	return nil, errNotInFake
}
func (f *fakeStore) SaveAgentPrefs(context.Context, string, []models.AgentModelPref) ([]*models.AgentModelPref, error) {
	return nil, errNotInFake
}

func (f *fakeStore) Models() *modelcatalog.Catalog { return modelcatalog.Embedded() }

// RoutingFor answers f.routes; f.routingErr or f.fail fail it; f.lentOn
// makes it the lent key.
func (f *fakeStore) RoutingFor(context.Context, string) (map[string]models.EphemeralAgentRoute, bool, error) {
	if f.fail != nil {
		return nil, false, f.fail
	}
	if f.routingErr != nil {
		return nil, false, f.routingErr
	}
	return f.routes, f.lentOn, nil
}

// TakeLentPlan counts in f.lentUsed up to f.lentCap.
func (f *fakeStore) TakeLentPlan(_ context.Context, coachID string, _ time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lentUsed[coachID] >= f.lentCap {
		return 0, store.ErrLentCapReached
	}
	f.lentUsed[coachID]++
	return f.lentUsed[coachID], nil
}

func (f *fakeStore) ReturnLentPlan(_ context.Context, coachID string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lentUsed[coachID] > 0 {
		f.lentUsed[coachID]--
	}
	return nil
}

func (f *fakeStore) LentStatus(_ context.Context, coachID string, _ time.Time) (*models.LentKeyStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.lentOn {
		return nil, nil
	}
	return &models.LentKeyStatus{Provider: "gemini", ProviderLabel: "Google Gemini", Used: f.lentUsed[coachID],
		MonthlyPlans: f.lentCap, ResetsOn: "2027-01-01"}, nil
}

// copyDoc round-trips through JSON, as a real database would.
func copyDoc(doc map[string]interface{}) map[string]interface{} {
	raw, _ := json.Marshal(doc)
	var out map[string]interface{}
	_ = json.Unmarshal(raw, &out)
	return out
}

func (f *fakeStore) CreatePlan(_ context.Context, doc map[string]interface{}) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	if f.createPlanErr != nil {
		return f.createPlanErr
	}
	id, _ := doc["planId"].(string)
	f.plans[id] = copyDoc(doc)
	return nil
}

func (f *fakeStore) SavePlan(_ context.Context, id string, doc map[string]interface{}) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	if f.savePlanErr != nil {
		return f.savePlanErr
	}
	// Like MongoDB's filter on _id and revision: a deleted plan, or one that has
	// moved to another revision, is not written.
	if cur, ok := f.plans[id]; !ok || store.RevisionOf(cur) != store.RevisionOf(doc) {
		return store.ErrPlanNotFound
	}
	f.plans[id] = copyDoc(doc)
	f.savedPlans = append(f.savedPlans, copyDoc(doc))
	return nil
}

func (f *fakeStore) AdvancePlan(_ context.Context, id string, from int, doc map[string]interface{}) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	cur, ok := f.plans[id]
	if !ok {
		return store.ErrPlanNotFound
	}
	if store.RevisionOf(cur) != from {
		return store.ErrRevisionConflict
	}
	f.plans[id] = copyDoc(doc)
	return nil
}

func (f *fakeStore) SavePlanRevision(_ context.Context, rev *models.PlanRevision) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	cp := *rev
	if rev.Plan != nil {
		cp.Plan = copyDoc(rev.Plan)
	}
	if f.revisions[rev.PlanID] == nil {
		f.revisions[rev.PlanID] = map[int]*models.PlanRevision{}
	}
	f.revisions[rev.PlanID][rev.Revision] = &cp
	return nil
}

func (f *fakeStore) ListPlanRevisions(_ context.Context, id string) ([]*models.PlanRevision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	var out []*models.PlanRevision
	for n := 1; n <= len(f.revisions[id])+64; n++ {
		if rev, ok := f.revisions[id][n]; ok {
			cp := *rev
			cp.Plan = nil
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (f *fakeStore) GetPlanRevision(_ context.Context, id string, n int) (*models.PlanRevision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	rev, ok := f.revisions[id][n]
	if !ok {
		return nil, store.ErrRevisionNotFound
	}
	cp := *rev
	if rev.Plan != nil {
		cp.Plan = copyDoc(rev.Plan)
	}
	return &cp, nil
}

func (f *fakeStore) GetPlan(_ context.Context, id string) (map[string]interface{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	doc, ok := f.plans[id]
	if !ok {
		return nil, store.ErrPlanNotFound
	}
	return copyDoc(doc), nil
}

func (f *fakeStore) ListPlans(_ context.Context, coachID string) ([]map[string]interface{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	var out []map[string]interface{}
	for _, d := range f.plans {
		if d["coachId"] == coachID {
			out = append(out, copyDoc(d))
		}
	}
	return out, nil
}

func (f *fakeStore) DeletePlan(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	if _, ok := f.plans[id]; !ok {
		return store.ErrPlanNotFound
	}
	delete(f.plans, id)
	delete(f.revisions, id)
	return nil
}

func (f *fakeStore) SavePlanImage(_ context.Context, img *models.PlanImage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	cp := *img
	f.images[img.Ref] = &cp
	return nil
}

func (f *fakeStore) SaveAgentRuns(_ context.Context, runs *models.AgentRuns) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	cp := *runs
	f.runs[runs.PlanID] = &cp
	return nil
}

// ListAgentRuns returns the coach's stored runs (one per plan in the fake), at most limit.
func (f *fakeStore) ListAgentRuns(_ context.Context, coachID string, limit int) ([]*models.AgentRunsRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	out := []*models.AgentRunsRecord{}
	for _, r := range f.runs {
		if r.CoachID == coachID && len(out) < limit {
			out = append(out, &models.AgentRunsRecord{PlanID: r.PlanID, Revision: r.Revision, Runs: r.Runs, OrchestrationLatencyMs: r.OrchestrationLatencyMs})
		}
	}
	return out, nil
}

// PublishPlanEvent stores the event and sends it to open subscriptions, like Redis.
func (f *fakeStore) PublishPlanEvent(_ context.Context, id string, event []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.events[id] = append(f.events[id], string(event))
	for _, ch := range f.subscribers[id] {
		ch <- string(event)
	}
	return nil
}

// PlanEvents returns the stored events as buffered and the later ones live.
func (f *fakeStore) PlanEvents(_ context.Context, id string) (*store.EventStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	if f.eventsErr != nil {
		return nil, f.eventsErr
	}
	ch := make(chan string, 64)
	f.subscribers[id] = append(f.subscribers[id], ch)
	var once sync.Once
	return &store.EventStream{
		Buffered: append([]string(nil), f.events[id]...),
		Live:     ch,
		Close: func() {
			once.Do(func() {
				f.mu.Lock()
				defer f.mu.Unlock()
				subs := f.subscribers[id]
				for i, c := range subs {
					if c == ch {
						f.subscribers[id] = append(subs[:i], subs[i+1:]...)
						break
					}
				}
				close(ch)
			})
		},
	}, nil
}

func (f *fakeStore) SaveSharedLink(_ context.Context, link *models.SharedLink) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	cp := *link
	cp.CreatedAt = time.Now()
	f.links[link.ShortCode] = &cp
	return nil
}

func (f *fakeStore) GetSharedLink(_ context.Context, code string) (*models.SharedLink, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	link, ok := f.links[code]
	if !ok || (link.ExpiresAt != nil && time.Now().After(*link.ExpiresAt)) {
		return nil, store.ErrLinkNotFound
	}
	link.ViewCount++
	cp := *link
	return &cp, nil
}
