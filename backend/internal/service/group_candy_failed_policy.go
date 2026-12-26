package service

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

func groupAllowsCandyFailedAccounts(group *Group) bool {
	return group != nil && group.AllowCandyFailedAccounts && groupSupportsOpenAIFast(group.Platform)
}

func candyFailedAccountsAllowed(ctx context.Context) bool {
	if filter, ok := ctx.Value(groupOAuthOnlyFilterContextKey{}).(groupOAuthOnlyFilter); ok {
		return filter.allowCandyFailed
	}
	group, ok := ctx.Value(ctxkey.Group).(*Group)
	return ok && IsGroupContextValid(group) && groupAllowsCandyFailedAccounts(group)
}

func withoutForeignCandyFailedPolicy(ctx context.Context, groupID int64) context.Context {
	filter, ok := ctx.Value(groupOAuthOnlyFilterContextKey{}).(groupOAuthOnlyFilter)
	if ok {
		if filter.groupID == groupID || !filter.allowCandyFailed {
			return ctx
		}
		filter.allowCandyFailed = false
		return context.WithValue(ctx, groupOAuthOnlyFilterContextKey{}, filter)
	}
	group, ok := ctx.Value(ctxkey.Group).(*Group)
	if !ok || group == nil || group.ID == groupID || !groupAllowsCandyFailedAccounts(group) {
		return ctx
	}
	return context.WithValue(ctx, groupOAuthOnlyFilterContextKey{}, groupOAuthOnlyFilter{groupID: groupID})
}

func (a *Account) IsSchedulableWithContext(ctx context.Context) bool {
	return a.isSchedulableIgnoringCandyTest() && (!a.IsCandyTestBlocked() || candyFailedAccountsAllowed(ctx))
}

func (s *SchedulerSnapshotService) schedulableAccountPredicate(ctx context.Context, groupID *int64) func(*Account) bool {
	resolved, allowed := false, false
	return func(account *Account) bool {
		if account == nil || !account.isSchedulableIgnoringCandyTest() {
			return false
		}
		if !account.IsCandyTestBlocked() {
			return true
		}
		if !resolved {
			resolved = true
			allowed = s.groupAllowsCandyFailedAccounts(ctx, groupID)
		}
		return allowed
	}
}

func (s *SchedulerSnapshotService) groupAllowsCandyFailedAccounts(ctx context.Context, groupID *int64) bool {
	if groupID == nil || *groupID <= 0 {
		return false
	}
	if filter, ok := ctx.Value(groupOAuthOnlyFilterContextKey{}).(groupOAuthOnlyFilter); ok && filter.groupID == *groupID {
		return filter.allowCandyFailed
	}
	return candyFailedAccountsAllowed(resolveGroupOAuthOnlyFilter(ctx, groupID, s, nil))
}
