//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

type candyPolicyGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
	calls  int
}

func (r *candyPolicyGroupRepo) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	r.calls++
	if group := r.groups[id]; group != nil {
		return group, nil
	}
	return nil, errors.New("group unavailable")
}

func candyPolicyGroup(id int64, platform string, allow bool) *Group {
	return &Group{ID: id, Platform: platform, Status: StatusActive, Hydrated: true, AllowCandyFailedAccounts: allow}
}

func candyFailedAccount(id int64, accountType string) *Account {
	snapshot := CandyTestSnapshot{}
	appendCandyTestSample(&snapshot, CandyTestSample{Status: "failed"})
	appendCandyTestSample(&snapshot, CandyTestSample{Status: "failed"})
	return &Account{
		ID: id, Platform: PlatformOpenAI, Type: accountType, Status: StatusActive, Schedulable: true, Concurrency: 1,
		Extra: map[string]any{CandyTestExtraKey: snapshot, CandyTestBlockedExtraKey: true},
	}
}

func TestCandyGroupBypassSelectsFailedAccountOnlyForAllowedGroup(t *testing.T) {
	const allowedGroup, strictGroup = int64(10201), int64(10202)
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	restrictions := map[string]func(*Account){
		"none":           nil,
		"manual pause":   func(a *Account) { a.Schedulable = false },
		"rate limited":   func(a *Account) { a.RateLimitResetAt = &future },
		"temp paused":    func(a *Account) { a.TempUnschedulableUntil = &future },
		"overloaded":     func(a *Account) { a.OverloadUntil = &future },
		"auth error":     func(a *Account) { a.Status = StatusError },
		"account expire": func(a *Account) { a.AutoPauseOnExpired = true; a.ExpiresAt = &past },
	}
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeAPIKey} {
		for _, advanced := range []string{"true", "false"} {
			for restriction, apply := range restrictions {
				for _, groupID := range []int64{allowedGroup, strictGroup} {
					name := accountType + "/advanced=" + advanced + "/" + restriction
					if groupID == strictGroup {
						name += "/strict group"
					}
					t.Run(name, func(t *testing.T) {
						groupID := groupID
						ctx := context.WithValue(context.Background(), ctxkey.Group, candyPolicyGroup(groupID, PlatformOpenAI, groupID == allowedGroup))
						primary := candyFailedAccount(34001, accountType)
						primary.GroupIDs = []int64{allowedGroup, strictGroup}
						if apply != nil {
							apply(primary)
						}
						backup := &Account{ID: 34002, Platform: PlatformOpenAI, Type: accountType, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 5, GroupIDs: []int64{allowedGroup, strictGroup}}
						cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:candy_session": primary.ID}}
						svc := &OpenAIGatewayService{
							accountRepo:      schedulerTestOpenAIAccountRepo{accounts: []Account{*primary, *backup}},
							cache:            cache,
							cfg:              &config.Config{},
							rateLimitService: newOpenAIAdvancedSchedulerRateLimitService(advanced),
							schedulerSnapshot: &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
								snapshotAccounts: []*Account{primary, backup},
								accountsByID:     map[int64]*Account{primary.ID: primary, backup.ID: backup},
							}},
							concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
						}
						expected := backup.ID
						if groupID == allowedGroup && apply == nil {
							expected = primary.ID
						}
						selection, _, err := svc.SelectAccountWithScheduler(ctx, &groupID, "", "candy_session", "gpt-5.1", nil, OpenAIUpstreamTransportAny, false)
						require.NoError(t, err)
						require.NotNil(t, selection)
						require.Equal(t, expected, selection.Account.ID)
						if selection.ReleaseFunc != nil {
							selection.ReleaseFunc()
						}
						if expected == primary.ID {
							require.Equal(t, primary.ID, cache.sessionBindings["openai:candy_session"])
						}
						selected, err := svc.SelectAccountForModelWithExclusions(ctx, &groupID, "", "gpt-5.1", nil)
						require.NoError(t, err)
						require.Equal(t, expected, selected.ID)
					})
				}
			}
		}
	}
}

func TestCandyGroupBypassSnapshotListResolvesPolicyPerGroup(t *testing.T) {
	failed := candyFailedAccount(35001, AccountTypeOAuth)
	healthy := &Account{ID: 35002, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true}
	newService := func(accounts ...*Account) (*SchedulerSnapshotService, *candyPolicyGroupRepo) {
		repo := &candyPolicyGroupRepo{groups: map[int64]*Group{
			1: candyPolicyGroup(1, PlatformOpenAI, true),
			2: candyPolicyGroup(2, PlatformOpenAI, false),
			3: candyPolicyGroup(3, PlatformComposite, true),
			4: candyPolicyGroup(4, PlatformAnthropic, true),
		}}
		return &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{snapshotAccounts: accounts}, groupRepo: repo}, repo
	}
	list := func(ctx context.Context, svc *SchedulerSnapshotService, groupID *int64) []int64 {
		accounts, _, err := svc.ListSchedulableAccounts(ctx, groupID, PlatformOpenAI, false)
		require.NoError(t, err)
		ids := make([]int64, 0, len(accounts))
		for i := range accounts {
			ids = append(ids, accounts[i].ID)
		}
		return ids
	}
	id := func(v int64) *int64 { return &v }
	svc, repo := newService(failed, healthy)
	ctx := context.Background()
	require.Equal(t, []int64{35001, 35002}, list(ctx, svc, id(1)))
	require.Equal(t, []int64{35002}, list(ctx, svc, id(2)))
	require.Equal(t, []int64{35001, 35002}, list(ctx, svc, id(3)))
	require.Equal(t, []int64{35002}, list(ctx, svc, id(4)))
	require.Equal(t, []int64{35002}, list(ctx, svc, nil))

	foreign := withGroupOAuthOnlyFilter(ctx, candyPolicyGroup(1, PlatformOpenAI, true))
	require.Equal(t, []int64{35002}, list(foreign, svc, id(2)))
	require.Equal(t, []int64{35002}, list(foreign, svc, id(99)), "a lookup failure must not inherit another group's bypass")
	foreignGroup := context.WithValue(ctx, ctxkey.Group, candyPolicyGroup(1, PlatformOpenAI, true))
	require.Equal(t, []int64{35002}, list(foreignGroup, svc, id(99)))
	svc.groupRepo = nil
	require.Equal(t, []int64{35002}, list(foreign, svc, id(99)))

	repo.calls = 0
	installed, installedRepo := newService(failed, healthy)
	require.Equal(t, []int64{35001, 35002}, list(foreign, installed, id(1)))
	require.Zero(t, installedRepo.calls)
	healthyOnly, healthyRepo := newService(healthy)
	require.Equal(t, []int64{35002}, list(ctx, healthyOnly, id(1)))
	require.Zero(t, healthyRepo.calls)
}

func TestCandyGroupBypassKeepsStickyAndDefaultsStrict(t *testing.T) {
	account := candyFailedAccount(36001, AccountTypeOAuth)
	allowed := withGroupOAuthOnlyFilter(context.Background(), candyPolicyGroup(1, PlatformOpenAI, true))
	strict := withGroupOAuthOnlyFilter(allowed, candyPolicyGroup(2, PlatformOpenAI, false))
	require.False(t, account.IsSchedulable())
	require.False(t, account.IsSchedulableWithContext(context.Background()))
	require.True(t, account.IsSchedulableWithContext(allowed))
	require.False(t, account.IsSchedulableWithContext(strict))
	require.True(t, account.IsSchedulableForModelWithContext(allowed, "gpt-5.1"))
	svc := &GatewayService{}
	require.False(t, svc.ShouldClearStickyAccount(allowed, account, "gpt-5.1"))
	require.True(t, svc.ShouldClearStickyAccount(strict, account, "gpt-5.1"))
	require.True(t, svc.isAccountSchedulableForSelection(allowed, account))
	require.False(t, svc.isAccountSchedulableForSelection(strict, account))
}

func TestCandyGroupBypassStillAppliesUsageThreshold(t *testing.T) {
	accountSchedulingThresholdsSF.Forget(SettingKeyAccountSchedulingThresholds)
	accountSchedulingThresholdsCache.Store(&cachedAccountSchedulingThresholds{})
	settings := newMockSettingRepo()
	settings.data[SettingKeyAccountSchedulingThresholds] = `{"openai":80}`
	repo := &rateLimitAccountRepoStub{}
	limiter := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	limiter.SetSettingService(NewSettingService(settings, &config.Config{}))
	account := candyFailedAccount(37001, AccountTypeOAuth)
	account.Extra["codex_7d_used_percent"] = 91.5
	account.Extra["codex_7d_reset_at"] = time.Now().UTC().Add(6 * time.Hour).Format(time.RFC3339)
	ctx := withGroupOAuthOnlyFilter(context.Background(), candyPolicyGroup(1, PlatformOpenAI, true))
	require.True(t, account.IsSchedulableWithContext(ctx))
	require.True(t, limiter.ApplyAccountSchedulingThreshold(ctx, account))
	require.Equal(t, 1, repo.tempCalls)
	require.False(t, account.IsSchedulableWithContext(ctx))
}

func TestAdminGroupAllowCandyFailedAccounts(t *testing.T) {
	for _, simple := range []bool{false, true} {
		repo := &groupRepoStubForAdmin{}
		svc := &adminServiceImpl{groupRepo: repo}
		if simple {
			svc.cfg = &config.Config{RunMode: config.RunModeSimple}
		}
		_, err := svc.CreateGroup(context.Background(), &CreateGroupInput{Name: "Candy", Platform: PlatformOpenAI, RateMultiplier: 1, AllowCandyFailedAccounts: true})
		require.NoError(t, err)
		require.True(t, repo.created.AllowCandyFailedAccounts)
		repo.getByID = repo.created
		repo.getByID.ID = 1
		_, err = svc.UpdateGroup(context.Background(), 1, &UpdateGroupInput{Name: "Renamed"})
		require.NoError(t, err)
		require.True(t, repo.updated.AllowCandyFailedAccounts)
		disabled := false
		_, err = svc.UpdateGroup(context.Background(), 1, &UpdateGroupInput{AllowCandyFailedAccounts: &disabled})
		require.NoError(t, err)
		require.False(t, repo.updated.AllowCandyFailedAccounts)
	}
	repo := &groupRepoStubForAdmin{}
	svc := &adminServiceImpl{groupRepo: repo}
	_, err := svc.CreateGroup(context.Background(), &CreateGroupInput{Name: "Other", Platform: PlatformAnthropic, RateMultiplier: 1, AllowCandyFailedAccounts: true})
	require.NoError(t, err)
	require.False(t, repo.created.AllowCandyFailedAccounts)
	require.True(t, cloneGroupForDuplicate(candyPolicyGroup(1, PlatformOpenAI, true), "op").AllowCandyFailedAccounts)
}

func TestAPIKeyAuthSnapshotGroupAllowCandyFailedAccountsRoundtrip(t *testing.T) {
	groupID := int64(54)
	group := candyPolicyGroup(groupID, PlatformOpenAI, true)
	apiKey := &APIKey{ID: 86, UserID: 42, GroupID: &groupID, Key: "sk-candy-policy", Status: StatusActive, User: &User{ID: 42, Status: StatusActive}, Group: group}
	svc := &APIKeyService{}
	payload, err := json.Marshal(&APIKeyAuthCacheEntry{Snapshot: svc.snapshotFromAPIKey(context.Background(), apiKey)})
	require.NoError(t, err)
	var cached APIKeyAuthCacheEntry
	require.NoError(t, json.Unmarshal(payload, &cached))
	materialized, used, err := svc.applyAuthCacheEntry(apiKey.Key, &cached)
	require.NoError(t, err)
	require.True(t, used)
	require.True(t, materialized.Group.AllowCandyFailedAccounts)
}
