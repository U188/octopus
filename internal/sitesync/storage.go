package sitesync

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/U188/octopus/internal/db"
	"github.com/U188/octopus/internal/model"
	"github.com/U188/octopus/internal/op"
	"github.com/U188/octopus/internal/utils/log"
	"gorm.io/gorm"
)

func loadSiteAccount(ctx context.Context, accountID int) (*model.Site, *model.SiteAccount, error) {
	account, err := op.SiteAccountGet(accountID, ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("site account not found")
	}
	siteRecord, err := op.SiteGet(account.SiteID, ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("site not found")
	}
	return siteRecord, account, nil
}

func listChannelBindingsByAccount(ctx context.Context, accountID int) ([]model.SiteChannelBinding, error) {
	var bindings []model.SiteChannelBinding
	if err := db.GetDB().WithContext(ctx).Where("site_account_id = ?", accountID).Order("id ASC").Find(&bindings).Error; err != nil {
		return nil, err
	}
	return bindings, nil
}

func deleteManagedChannelsByAccount(ctx context.Context, accountID int) error {
	bindings, err := listChannelBindingsByAccount(ctx, accountID)
	if err != nil {
		return err
	}
	for _, binding := range bindings {
		if err := op.ChannelDelManaged(binding.ChannelID, ctx); err != nil {
			if isMissingManagedChannelError(err) {
				log.Warnf("managed channel %d already missing; deleting stale site binding", binding.ChannelID)
				continue
			}
			return fmt.Errorf("failed to delete managed channel %d: %w", binding.ChannelID, err)
		}
	}
	return db.GetDB().WithContext(ctx).Where("site_account_id = ?", accountID).Delete(&model.SiteChannelBinding{}).Error
}

func isMissingManagedChannelError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "channel not found")
}

func persistSyncSnapshot(ctx context.Context, accountID int, snapshot *syncSnapshot) error {
	if snapshot == nil {
		return newSnapshotNilError()
	}
	now := time.Now()
	err := db.GetDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existingGroups []model.SiteUserGroup
		if err := tx.Where("site_account_id = ?", accountID).Find(&existingGroups).Error; err != nil {
			return err
		}
		existingGroupMap := make(map[string]model.SiteUserGroup, len(existingGroups))
		for _, group := range existingGroups {
			existingGroupMap[model.NormalizeSiteGroupKey(group.GroupKey)] = group
		}

		if err := tx.Where("site_account_id = ?", accountID).Delete(&model.SiteUserGroup{}).Error; err != nil {
			return err
		}

		var existingTokens []model.SiteToken
		if err := tx.Where("site_account_id = ? AND purpose = ?", accountID, model.SiteCredentialPurposeChat).Order("id ASC").Find(&existingTokens).Error; err != nil {
			return err
		}

		var existingModels []model.SiteModel
		if err := tx.Where("site_account_id = ?", accountID).Find(&existingModels).Error; err != nil {
			return err
		}
		existingModelMap := make(map[string]model.SiteModel, len(existingModels))
		for _, item := range existingModels {
			key := model.NormalizeSiteGroupKey(item.GroupKey) + "\x00" + strings.TrimSpace(item.ModelName)
			existingModelMap[key] = item
		}

		updatePayload := map[string]any{
			"last_sync_at":      &now,
			"last_sync_status":  snapshot.status,
			"last_sync_message": sanitizeSiteStatusText(snapshot.message),
			"balance":           snapshot.balance,
			"balance_used":      snapshot.balanceUsed,
			"today_income":      snapshot.todayIncome,
		}
		if err := tx.Model(&model.SiteAccount{}).Where("id = ?", accountID).Updates(updatePayload).Error; err != nil {
			return err
		}
		if strings.TrimSpace(snapshot.accessToken) != "" {
			if err := upsertSessionCredentialTx(tx, accountID, strings.TrimSpace(snapshot.accessToken), snapshot.tokenExpiresAt); err != nil {
				return err
			}
		}
		if strings.TrimSpace(snapshot.refreshToken) != "" {
			if err := upsertRefreshCredentialTx(tx, accountID, strings.TrimSpace(snapshot.refreshToken)); err != nil {
				return err
			}
		}

		groupResultMap := make(map[string]siteGroupSyncResult, len(snapshot.groupResults))
		for _, result := range snapshot.groupResults {
			groupResultMap[model.NormalizeSiteGroupKey(result.GroupKey)] = result
		}
		for i := range snapshot.groups {
			snapshot.groups[i].SiteAccountID = accountID
			snapshot.groups[i].GroupKey = model.NormalizeSiteGroupKey(snapshot.groups[i].GroupKey)
			var existing *model.SiteUserGroup
			if item, ok := existingGroupMap[snapshot.groups[i].GroupKey]; ok {
				itemCopy := item
				existing = &itemCopy
				snapshot.groups[i].ProjectionDisabled = item.ProjectionDisabled
			}
			if result, ok := groupResultMap[snapshot.groups[i].GroupKey]; ok {
				applyPersistedGroupSyncState(&snapshot.groups[i], existing, result, now)
			} else if existing != nil {
				copyPersistedGroupSyncState(&snapshot.groups[i], *existing)
			}
		}
		mergedTokens := mergePersistedSiteTokens(accountID, existingTokens, snapshot.tokens, now, removedSiteGroupKeys(snapshot.groupResults))
		mergedTokens = dropTokensDuplicatingAccountCredentials(existingTokens, mergedTokens)
		incomingModels := preparePersistedSyncModels(accountID, snapshot.models, existingModelMap, now)
		finalModels := mergePersistedSiteModelsByGroup(existingModels, incomingModels, snapshot.groupResults)

		if len(snapshot.groups) > 0 {
			if err := tx.Create(&snapshot.groups).Error; err != nil {
				return err
			}
		}
		// 按稳定 ID upsert：仅删除本轮未保留的行，保留行原地更新，新行插入。
		// 删全表重建会每轮轮换全部 Token ID，使用户按旧 ID 提交的禁用/删除操作失效。
		keptTokenIDs := make([]int, 0, len(mergedTokens))
		for i := range mergedTokens {
			mergedTokens[i].Purpose = model.SiteCredentialPurposeChat
			if mergedTokens[i].ID != 0 {
				keptTokenIDs = append(keptTokenIDs, mergedTokens[i].ID)
			}
		}
		staleTokens := tx.Where("site_account_id = ? AND purpose = ? AND (source IS NULL OR source <> ?)", accountID, model.SiteCredentialPurposeChat, "account")
		if len(keptTokenIDs) > 0 {
			staleTokens = staleTokens.Where("id NOT IN ?", keptTokenIDs)
		}
		if err := staleTokens.Delete(&model.SiteToken{}).Error; err != nil {
			return err
		}
		newTokens := make([]model.SiteToken, 0, len(mergedTokens))
		for i := range mergedTokens {
			if mergedTokens[i].ID != 0 {
				if err := tx.Save(&mergedTokens[i]).Error; err != nil {
					return err
				}
				continue
			}
			newTokens = append(newTokens, mergedTokens[i])
		}
		if len(newTokens) > 0 {
			if err := tx.Create(&newTokens).Error; err != nil {
				return err
			}
		}
		if len(finalModels) > 0 {
			if err := tx.Where("site_account_id = ?", accountID).Delete(&model.SiteModel{}).Error; err != nil {
				return err
			}
			if err := tx.Create(&finalModels).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Where("site_account_id = ?", accountID).Delete(&model.SiteModel{}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}

func dropTokensDuplicatingAccountCredentials(existingTokens []model.SiteToken, syncedTokens []model.SiteToken) []model.SiteToken {
	accountValues := make(map[string]struct{})
	for _, token := range existingTokens {
		if strings.TrimSpace(token.Source) != "account" {
			continue
		}
		value := model.NormalizeComparableSiteTokenValue(token.Token)
		if value != "" {
			accountValues[value] = struct{}{}
		}
	}
	if len(accountValues) == 0 {
		return syncedTokens
	}
	filtered := make([]model.SiteToken, 0, len(syncedTokens))
	for _, token := range syncedTokens {
		value := model.NormalizeComparableSiteTokenValue(token.Token)
		if _, duplicate := accountValues[value]; duplicate {
			continue
		}
		filtered = append(filtered, token)
	}
	return filtered
}

func preparePersistedSyncModels(accountID int, incoming []model.SiteModel, existingModelMap map[string]model.SiteModel, now time.Time) []model.SiteModel {
	prepared := make([]model.SiteModel, 0, len(incoming))
	for i := range incoming {
		item := incoming[i]
		item.SiteAccountID = accountID
		item.GroupKey = model.NormalizeSiteGroupKey(item.GroupKey)
		key := item.GroupKey + "\x00" + strings.TrimSpace(item.ModelName)
		if existing, ok := existingModelMap[key]; ok {
			item.ID = existing.ID
			item.Disabled = existing.Disabled
			item.Context1M = existing.Context1M
			applyPersistedRouteState(&item, &existing, now)
		} else {
			applyPersistedRouteState(&item, nil, now)
		}
		prepared = append(prepared, item)
	}
	return compactPersistedSiteModels(prepared)
}

func copyPersistedGroupSyncState(group *model.SiteUserGroup, existing model.SiteUserGroup) {
	group.ProjectionSuspended = existing.ProjectionSuspended
	group.ProjectionSuspendReason = existing.ProjectionSuspendReason
	group.ProjectionSuspendedAt = existing.ProjectionSuspendedAt
	group.ModelSyncStatus = existing.ModelSyncStatus
	group.ModelSyncMessage = existing.ModelSyncMessage
	group.ModelSyncAuthoritative = existing.ModelSyncAuthoritative
	group.ModelSyncModelCount = existing.ModelSyncModelCount
	group.LastModelSyncAt = existing.LastModelSyncAt
	group.LastModelSyncSuccessAt = existing.LastModelSyncSuccessAt
	group.ModelSyncFailureCount = existing.ModelSyncFailureCount
}

func applyPersistedGroupSyncState(group *model.SiteUserGroup, existing *model.SiteUserGroup, result siteGroupSyncResult, now time.Time) {
	if existing != nil {
		group.ModelSyncFailureCount = existing.ModelSyncFailureCount
		group.LastModelSyncSuccessAt = existing.LastModelSyncSuccessAt
	}
	group.ModelSyncStatus = modelSiteGroupSyncStatus(result.Status)
	group.ModelSyncMessage = sanitizeSiteStatusText(result.Message)
	group.ModelSyncAuthoritative = result.Authoritative
	group.ModelSyncModelCount = result.ModelCount
	group.LastModelSyncAt = &now

	switch result.Status {
	case siteGroupSyncStatusSynced:
		group.ProjectionSuspended = false
		group.ProjectionSuspendReason = ""
		group.ProjectionSuspendedAt = nil
		group.LastModelSyncSuccessAt = &now
		group.ModelSyncFailureCount = 0
	case siteGroupSyncStatusEmpty:
		group.ProjectionSuspended = true
		group.ProjectionSuspendReason = firstNonEmptyString(group.ModelSyncMessage, "上游当前无可用模型，已暂停投影")
		group.ProjectionSuspendedAt = &now
		group.ModelSyncFailureCount = 0
	case siteGroupSyncStatusRemoved:
		group.ProjectionSuspended = false
		group.ProjectionSuspendReason = ""
		group.ProjectionSuspendedAt = nil
		group.ModelSyncFailureCount = 0
	case siteGroupSyncStatusMissingKey:
		group.ProjectionSuspended = true
		group.ProjectionSuspendReason = firstNonEmptyString(group.ModelSyncMessage, "该分组没有可用 Key，已暂停投影")
		group.ProjectionSuspendedAt = &now
		group.ModelSyncFailureCount++
	case siteGroupSyncStatusFailed, siteGroupSyncStatusUnresolved:
		// 瞬时失败 / 未确认不是权威结论：保留既有暂停状态，只累加失败计数，
		// 避免已暂停（禁用保留）的投影分组被上游抖动意外"恢复"，
		// 进而触发渠道删除重建、丢失渠道 ID、参数覆盖和统计。
		if existing != nil {
			group.ProjectionSuspended = existing.ProjectionSuspended
			group.ProjectionSuspendReason = existing.ProjectionSuspendReason
			group.ProjectionSuspendedAt = existing.ProjectionSuspendedAt
		}
		group.ModelSyncFailureCount++
	default:
		if existing != nil {
			group.ProjectionSuspended = existing.ProjectionSuspended
			group.ProjectionSuspendReason = existing.ProjectionSuspendReason
			group.ProjectionSuspendedAt = existing.ProjectionSuspendedAt
		}
	}
}

func modelSiteGroupSyncStatus(status siteGroupSyncStatus) model.SiteGroupModelSyncStatus {
	switch status {
	case siteGroupSyncStatusSynced:
		return model.SiteGroupModelSyncStatusSynced
	case siteGroupSyncStatusEmpty:
		return model.SiteGroupModelSyncStatusEmpty
	case siteGroupSyncStatusFailed:
		return model.SiteGroupModelSyncStatusFailed
	case siteGroupSyncStatusUnresolved:
		return model.SiteGroupModelSyncStatusUnresolved
	case siteGroupSyncStatusMissingKey:
		return model.SiteGroupModelSyncStatusMissingKey
	case siteGroupSyncStatusRemoved:
		return model.SiteGroupModelSyncStatusRemoved
	default:
		return model.SiteGroupModelSyncStatusIdle
	}
}

func mergePersistedSiteModelsByGroup(existing []model.SiteModel, incoming []model.SiteModel, results []siteGroupSyncResult) []model.SiteModel {
	replaceGroups := make(map[string]struct{})
	for _, result := range results {
		switch result.Status {
		case siteGroupSyncStatusSynced, siteGroupSyncStatusEmpty, siteGroupSyncStatusRemoved:
			replaceGroups[model.NormalizeSiteGroupKey(result.GroupKey)] = struct{}{}
		}
	}

	merged := make([]model.SiteModel, 0, len(existing)+len(incoming))
	for _, item := range existing {
		groupKey := model.NormalizeSiteGroupKey(item.GroupKey)
		if _, ok := replaceGroups[groupKey]; ok {
			continue
		}
		item.GroupKey = groupKey
		item.ModelName = strings.TrimSpace(item.ModelName)
		if item.ModelName == "" {
			continue
		}
		merged = append(merged, item)
	}
	merged = append(merged, incoming...)
	return compactPersistedSiteModels(merged)
}

func removedSiteGroupKeys(results []siteGroupSyncResult) map[string]struct{} {
	removed := make(map[string]struct{})
	for _, result := range results {
		if result.Status != siteGroupSyncStatusRemoved || !result.Authoritative {
			continue
		}
		groupKey := model.NormalizeSiteGroupKey(result.GroupKey)
		if groupKey == "" {
			continue
		}
		removed[groupKey] = struct{}{}
	}
	return removed
}

func mergePersistedSiteTokens(accountID int, existingTokens []model.SiteToken, incomingTokens []model.SiteToken, now time.Time, removedGroups map[string]struct{}) []model.SiteToken {
	preparedExisting := make([]model.SiteToken, 0, len(existingTokens))
	for _, token := range existingTokens {
		token.SiteAccountID = accountID
		token.GroupKey = model.NormalizeSiteGroupKey(token.GroupKey)
		token.GroupName = model.NormalizeSiteGroupName(token.GroupKey, token.GroupName)
		token.Token = strings.TrimSpace(token.Token)
		token.ValueStatus = model.NormalizeSiteTokenValueStatus(token.ValueStatus, token.Token)
		if token.ValueStatus == model.SiteTokenValueStatusMaskedPending {
			token.Enabled = false
			token.IsDefault = false
		}
		preparedExisting = append(preparedExisting, token)
	}

	readyCandidates := make([]model.SiteToken, 0)
	existingSourceByID := make(map[int]string, len(preparedExisting))
	for _, token := range preparedExisting {
		if token.ID != 0 {
			existingSourceByID[token.ID] = strings.TrimSpace(token.Source)
		}
		if !model.IsReadySiteToken(token) || model.IsMaskedSiteTokenValue(token.Token) {
			continue
		}
		readyCandidates = append(readyCandidates, token)
	}

	result := make([]model.SiteToken, 0, len(incomingTokens)+len(preparedExisting))
	usedExistingIDs := make(map[int]struct{}, len(preparedExisting))

	for _, incoming := range incomingTokens {
		incoming.SiteAccountID = accountID
		incoming.GroupKey = model.NormalizeSiteGroupKey(incoming.GroupKey)
		incoming.GroupName = model.NormalizeSiteGroupName(incoming.GroupKey, incoming.GroupName)
		incoming.Token = strings.TrimSpace(incoming.Token)
		incoming.LastSyncAt = &now

		var merged model.SiteToken
		if model.IsMaskedSiteTokenValue(incoming.Token) {
			merged = mergeMaskedIncomingSiteToken(incoming, preparedExisting, readyCandidates, usedExistingIDs)
		} else {
			merged = mergeReadyIncomingSiteToken(incoming, preparedExisting, usedExistingIDs)
		}
		merged.SiteAccountID = accountID
		merged.LastSyncAt = &now
		merged.ValueStatus = model.NormalizeSiteTokenValueStatus(merged.ValueStatus, merged.Token)
		if merged.ValueStatus == model.SiteTokenValueStatusMaskedPending {
			merged.Enabled = false
			merged.IsDefault = false
		}
		if merged.ID != 0 && existingSourceByID[merged.ID] == "account" {
			continue
		}
		result = append(result, merged)
	}

	for _, existing := range preparedExisting {
		if existing.ID != 0 {
			if _, used := usedExistingIDs[existing.ID]; used {
				continue
			}
		}
		if strings.TrimSpace(existing.Source) != "manual" {
			continue
		}
		if _, removed := removedGroups[model.NormalizeSiteGroupKey(existing.GroupKey)]; removed {
			continue
		}
		if conflictsWithIncomingSiteToken(existing, result) {
			continue
		}
		existing.LastSyncAt = &now
		result = append(result, existing)
	}

	sort.SliceStable(result, func(i, j int) bool {
		if result[i].GroupKey == result[j].GroupKey {
			if result[i].Name == result[j].Name {
				return result[i].ID < result[j].ID
			}
			return result[i].Name < result[j].Name
		}
		return result[i].GroupKey < result[j].GroupKey
	})

	// 保留匹配到的既有行 ID（稳定标识），持久化时按 ID upsert 而非删全表重建：
	// 若每轮同步轮换全部 Token ID，用户面对旧 ID 的禁用/删除操作会被静默吞掉。
	return result
}

func conflictsWithIncomingSiteToken(existing model.SiteToken, incoming []model.SiteToken) bool {
	existingGroup := model.NormalizeSiteGroupKey(existing.GroupKey)
	existingName := normalizeSiteTokenName(existing.Name)
	for _, token := range incoming {
		if model.NormalizeSiteGroupKey(token.GroupKey) != existingGroup {
			continue
		}
		if normalizeSiteTokenName(token.Name) != existingName {
			continue
		}
		if sameComparableSiteTokenValue(existing.Token, token.Token) {
			continue
		}
		return true
	}
	return false
}

func mergeReadyIncomingSiteToken(incoming model.SiteToken, existingTokens []model.SiteToken, usedExistingIDs map[int]struct{}) model.SiteToken {
	incoming.ValueStatus = model.SiteTokenValueStatusReady
	for _, existing := range existingTokens {
		if shouldKeepIncomingSeparateFromExistingAccountToken(incoming, existing) {
			continue
		}
		if existing.ID != 0 {
			if _, used := usedExistingIDs[existing.ID]; used {
				continue
			}
		}
		if !sameComparableSiteTokenValue(existing.Token, incoming.Token) {
			continue
		}
		if model.NormalizeSiteGroupKey(existing.GroupKey) != incoming.GroupKey {
			continue
		}
		incoming.ID = existing.ID
		incomingsToken := strings.TrimSpace(incoming.Token)
		existingToken := strings.TrimSpace(existing.Token)
		if existingToken != "" && existingToken != incomingsToken {
			incoming.Token = existingToken
		}
		incoming.Enabled = existing.Enabled
		if existing.ID != 0 {
			usedExistingIDs[existing.ID] = struct{}{}
		}
		return incoming
	}
	for _, existing := range existingTokens {
		if shouldKeepIncomingSeparateFromExistingAccountToken(incoming, existing) {
			continue
		}
		if existing.ID != 0 {
			if _, used := usedExistingIDs[existing.ID]; used {
				continue
			}
		}
		if !sameComparableSiteTokenValue(existing.Token, incoming.Token) {
			continue
		}
		incoming.ID = existing.ID
		incomingsToken := strings.TrimSpace(incoming.Token)
		existingToken := strings.TrimSpace(existing.Token)
		if existingToken != "" && existingToken != incomingsToken {
			incoming.Token = existingToken
		}
		incoming.Enabled = existing.Enabled
		if existing.ID != 0 {
			usedExistingIDs[existing.ID] = struct{}{}
		}
		return incoming
	}
	for _, existing := range existingTokens {
		if shouldKeepIncomingSeparateFromExistingAccountToken(incoming, existing) {
			continue
		}
		if existing.ID != 0 {
			if _, used := usedExistingIDs[existing.ID]; used {
				continue
			}
		}
		if strings.TrimSpace(existing.Source) == "manual" {
			continue
		}
		if normalizeSiteTokenName(existing.Name) != normalizeSiteTokenName(incoming.Name) {
			continue
		}
		if model.NormalizeSiteGroupKey(existing.GroupKey) != incoming.GroupKey {
			continue
		}
		incoming.ID = existing.ID
		incoming.Enabled = existing.Enabled
		if existing.ID != 0 {
			usedExistingIDs[existing.ID] = struct{}{}
		}
		return incoming
	}
	return incoming
}

func shouldKeepIncomingSeparateFromExistingAccountToken(incoming model.SiteToken, existing model.SiteToken) bool {
	return strings.TrimSpace(existing.Source) == "account" && strings.TrimSpace(incoming.Source) != "account"
}

func mergeMaskedIncomingSiteToken(incoming model.SiteToken, existingTokens []model.SiteToken, readyCandidates []model.SiteToken, usedExistingIDs map[int]struct{}) model.SiteToken {
	incoming.ValueStatus = model.SiteTokenValueStatusMaskedPending

	for _, existing := range existingTokens {
		if existing.ID != 0 {
			if _, used := usedExistingIDs[existing.ID]; used {
				continue
			}
		}
		if normalizeSiteTokenName(existing.Name) != normalizeSiteTokenName(incoming.Name) {
			continue
		}
		if model.NormalizeSiteGroupKey(existing.GroupKey) != incoming.GroupKey {
			continue
		}
		if model.IsReadySiteToken(existing) && !model.IsMaskedSiteTokenValue(existing.Token) && siteMaskedTokenMatches(existing.Token, incoming.Token) {
			if shouldKeepIncomingSeparateFromExistingAccountToken(incoming, existing) {
				incoming.Token = existing.Token
				incoming.ValueStatus = model.SiteTokenValueStatusReady
				incoming.Enabled = existing.Enabled
				return incoming
			}
			incoming.ID = existing.ID
			incoming.Token = existing.Token
			incoming.ValueStatus = model.SiteTokenValueStatusReady
			incoming.Enabled = existing.Enabled
			usedExistingIDs[existing.ID] = struct{}{}
			return incoming
		}
	}

	matches := make([]model.SiteToken, 0, 2)
	for _, existing := range readyCandidates {
		if existing.ID != 0 {
			if _, used := usedExistingIDs[existing.ID]; used {
				continue
			}
		}
		if normalizeSiteTokenName(incoming.Name) != "" && normalizeSiteTokenName(existing.Name) != normalizeSiteTokenName(incoming.Name) {
			continue
		}
		if !siteMaskedTokenMatches(existing.Token, incoming.Token) {
			continue
		}
		matches = append(matches, existing)
		if len(matches) > 1 {
			break
		}
	}
	if len(matches) == 1 {
		match := matches[0]
		if !shouldKeepIncomingSeparateFromExistingAccountToken(incoming, match) {
			incoming.ID = match.ID
		}
		incoming.Token = match.Token
		incoming.ValueStatus = model.SiteTokenValueStatusReady
		incoming.Enabled = match.Enabled
		if incoming.ID != 0 {
			usedExistingIDs[incoming.ID] = struct{}{}
		}
		return incoming
	}

	accountMatches := readyAccountTokenMaskedMatches(incoming, existingTokens, usedExistingIDs)
	if len(accountMatches) == 1 {
		match := accountMatches[0]
		incoming.Token = match.Token
		incoming.ValueStatus = model.SiteTokenValueStatusReady
		incoming.Enabled = match.Enabled
		return incoming
	}

	for _, existing := range existingTokens {
		if shouldKeepIncomingSeparateFromExistingAccountToken(incoming, existing) {
			continue
		}
		if existing.ID != 0 {
			if _, used := usedExistingIDs[existing.ID]; used {
				continue
			}
		}
		if normalizeSiteTokenName(existing.Name) != normalizeSiteTokenName(incoming.Name) {
			continue
		}
		if model.NormalizeSiteGroupKey(existing.GroupKey) != incoming.GroupKey {
			continue
		}
		if model.IsReadySiteToken(existing) && !model.IsMaskedSiteTokenValue(existing.Token) {
			// 掩码 token 匹配失败会把用户既有可用 Key 降级为 masked_pending 并禁用，
			// 可能因上游掩码格式抖动误伤用户 Key，必须以 error 级别暴露并留全上下文。
			log.Errorw("sitesync.token.masked_mismatch_demoted",
				"account", existing.SiteAccountID, "group", existing.GroupKey, "token_id", existing.ID)
			incoming.ID = existing.ID
			incoming.Enabled = false
			incoming.IsDefault = false
			if existing.ID != 0 {
				usedExistingIDs[existing.ID] = struct{}{}
			}
			return incoming
		}
		incoming.ID = existing.ID
		incomingsToken := strings.TrimSpace(incoming.Token)
		existingToken := strings.TrimSpace(existing.Token)
		if existingToken != "" && existingToken != incomingsToken {
			incoming.Token = existingToken
		}
		incoming.Enabled = false
		incoming.IsDefault = false
		if existing.ID != 0 {
			usedExistingIDs[existing.ID] = struct{}{}
		}
		return incoming
	}

	incoming.Enabled = false
	incoming.IsDefault = false
	return incoming
}

func readyAccountTokenMaskedMatches(incoming model.SiteToken, existingTokens []model.SiteToken, usedExistingIDs map[int]struct{}) []model.SiteToken {
	matches := make([]model.SiteToken, 0, 2)
	for _, existing := range existingTokens {
		if strings.TrimSpace(existing.Source) != "account" {
			continue
		}
		if existing.ID != 0 {
			if _, used := usedExistingIDs[existing.ID]; used {
				continue
			}
		}
		if !model.IsReadySiteToken(existing) || model.IsMaskedSiteTokenValue(existing.Token) {
			continue
		}
		if !siteMaskedTokenMatches(existing.Token, incoming.Token) {
			continue
		}
		matches = append(matches, existing)
		if len(matches) > 1 {
			return matches
		}
	}
	return matches
}

func normalizeSiteTokenName(name string) string {
	return strings.TrimSpace(name)
}

func siteMaskedTokenMatches(fullToken string, maskedToken string) bool {
	return model.SiteMaskedTokenMatches(fullToken, maskedToken)
}

func sameComparableSiteTokenValue(left string, right string) bool {
	normalizedLeft := model.NormalizeComparableSiteTokenValue(left)
	normalizedRight := model.NormalizeComparableSiteTokenValue(right)
	if normalizedLeft == "" || normalizedRight == "" {
		return false
	}
	return normalizedLeft == normalizedRight
}

func compactPersistedSiteModels(items []model.SiteModel) []model.SiteModel {
	if len(items) <= 1 {
		return items
	}
	seen := make(map[string]int, len(items))
	result := make([]model.SiteModel, 0, len(items))
	for _, item := range items {
		groupKey := model.NormalizeSiteGroupKey(item.GroupKey)
		modelName := strings.TrimSpace(item.ModelName)
		if modelName == "" {
			continue
		}
		item.GroupKey = groupKey
		item.ModelName = modelName
		key := groupKey + "\x00" + modelName
		if index, ok := seen[key]; ok {
			// Keep the row with stronger persisted state if duplicates slip through.
			if result[index].ManualOverride || result[index].RouteSource == model.SiteModelRouteSourceRuntimeLearned {
				continue
			}
			if item.ManualOverride || item.RouteSource == model.SiteModelRouteSourceRuntimeLearned {
				result[index] = item
			}
			continue
		}
		seen[key] = len(result)
		result = append(result, item)
	}
	return result
}

func inferSiteModelRouteType(item model.SiteModel) model.SiteModelRouteType {
	return model.InferSiteModelRouteType(item.ModelName)
}

func markRouteMetadataGuessed(rawPayload string, routeType model.SiteModelRouteType) string {
	metadata, ok := model.ParseSiteModelRouteMetadata(rawPayload)
	if !ok {
		metadata = &model.SiteModelRouteMetadata{}
	}
	metadata.RouteType = routeType
	metadata.RouteSupported = true
	metadata.RouteGuessed = true
	return metadata.Marshal()
}

func applyPersistedRouteState(item *model.SiteModel, existing *model.SiteModel, now time.Time) {
	if item == nil {
		return
	}

	if existing != nil && (existing.ManualOverride ||
		existing.RouteSource == model.SiteModelRouteSourceRuntimeLearned ||
		model.IsProjectedSiteModelRouteType(model.NormalizeSiteModelRouteType(existing.RouteType))) {
		item.RouteType = model.NormalizeSiteModelRouteType(existing.RouteType)
		item.RouteSource = model.NormalizeSiteModelRouteSource(existing.RouteSource, existing.ManualOverride)
		item.ManualOverride = existing.ManualOverride
		item.RouteRawPayload = existing.RouteRawPayload
		item.RouteUpdatedAt = existing.RouteUpdatedAt
		return
	}

	if routeType, routeRawPayload, explicit := resolveExplicitSyncRoute(item, existing); explicit {
		if !model.IsProjectedSiteModelRouteType(routeType) {
			// 最后一步：历史遗留的未识别路由按模型名称猜测，避免模型停留在待人工指定状态。
			routeType = model.InferSiteModelRouteType(item.ModelName)
			routeRawPayload = markRouteMetadataGuessed(routeRawPayload, routeType)
		}
		item.RouteType = routeType
		item.RouteSource = model.SiteModelRouteSourceSyncInferred
		item.ManualOverride = false
		item.RouteRawPayload = routeRawPayload
		if existing != nil &&
			model.NormalizeSiteModelRouteType(existing.RouteType) == routeType &&
			strings.TrimSpace(existing.RouteRawPayload) == strings.TrimSpace(routeRawPayload) &&
			!existing.ManualOverride &&
			existing.RouteSource == model.SiteModelRouteSourceSyncInferred {
			item.RouteUpdatedAt = existing.RouteUpdatedAt
			return
		}
		item.RouteUpdatedAt = &now
		return
	}

	item.RouteType = inferSiteModelRouteType(*item)
	item.RouteSource = model.SiteModelRouteSourceSyncInferred
	item.ManualOverride = false
	item.RouteRawPayload = ""
	if existing != nil &&
		model.NormalizeSiteModelRouteType(existing.RouteType) == item.RouteType &&
		strings.TrimSpace(existing.RouteRawPayload) == "" &&
		!existing.ManualOverride &&
		existing.RouteSource == model.SiteModelRouteSourceSyncInferred {
		item.RouteUpdatedAt = existing.RouteUpdatedAt
		return
	}
	item.RouteUpdatedAt = &now
}

func resolveExplicitSyncRoute(item *model.SiteModel, existing *model.SiteModel) (model.SiteModelRouteType, string, bool) {
	if item != nil {
		if metadata, ok := model.ParseSiteModelRouteMetadata(item.RouteRawPayload); ok {
			return metadata.RouteType, item.RouteRawPayload, true
		}
		if strings.TrimSpace(string(item.RouteType)) != "" {
			routeType := model.NormalizeSiteModelRouteType(item.RouteType)
			return routeType, strings.TrimSpace(item.RouteRawPayload), true
		}
	}
	if existing != nil {
		if metadata, ok := model.ParseSiteModelRouteMetadata(existing.RouteRawPayload); ok {
			return metadata.RouteType, existing.RouteRawPayload, true
		}
	}
	return "", "", false
}

func updateAccountSyncState(ctx context.Context, accountID int, status model.SiteExecutionStatus, message string, accessToken string) error {
	now := time.Now()
	updatePayload := map[string]any{
		"last_sync_at":      &now,
		"last_sync_status":  status,
		"last_sync_message": sanitizeSiteStatusText(message),
	}
	return db.GetDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.SiteAccount{}).Where("id = ?", accountID).Updates(updatePayload).Error; err != nil {
			return err
		}
		if strings.TrimSpace(accessToken) != "" {
			return upsertSessionCredentialTx(tx, accountID, strings.TrimSpace(accessToken), 0)
		}
		return nil
	})
}

func updateAccountCheckinState(ctx context.Context, account *model.SiteAccount, status model.SiteExecutionStatus, message string, success bool, accessToken string) error {
	if account == nil {
		return fmt.Errorf("site account is nil")
	}
	now := time.Now()
	updatePayload := map[string]any{
		"last_checkin_at":      &now,
		"last_checkin_status":  status,
		"last_checkin_message": sanitizeSiteStatusText(message),
	}
	account.LastCheckinAt = &now
	account.LastCheckinStatus = status
	if success {
		nextAt := buildNextRandomCheckinAt(account, now)
		account.NextAutoCheckinAt = nextAt
		updatePayload["next_auto_checkin_at"] = nextAt
	} else if !account.Enabled || !account.AutoCheckin || !account.RandomCheckin {
		account.NextAutoCheckinAt = nil
		updatePayload["next_auto_checkin_at"] = nil
	}
	return db.GetDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.SiteAccount{}).Where("id = ?", account.ID).Updates(updatePayload).Error; err != nil {
			return err
		}
		if strings.TrimSpace(accessToken) != "" {
			return upsertSessionCredentialTx(tx, account.ID, strings.TrimSpace(accessToken), account.TokenExpiresAt)
		}
		return nil
	})
}

func upsertSessionCredentialTx(tx *gorm.DB, accountID int, accessToken string, expiresAt int64) error {
	accessToken = strings.TrimSpace(accessToken)
	if accessToken == "" {
		return nil
	}
	var existing model.SiteCredential
	err := tx.Where("site_account_id = ? AND purpose = ?", accountID, model.SiteCredentialPurposeSession).First(&existing).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	row := model.SiteCredential{
		SiteAccountID: accountID,
		Purpose:       model.SiteCredentialPurposeSession,
		Name:          "session",
		Token:         accessToken,
		ValueStatus:   model.SiteTokenValueStatusReady,
		Enabled:       true,
		Source:        "sync",
		ExpiresAt:     expiresAt,
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return tx.Create(&row).Error
	}
	updates := map[string]any{
		"value":        row.Token,
		"value_status": row.ValueStatus,
		"enabled":      row.Enabled,
		"source":       row.Source,
	}
	if expiresAt > 0 {
		updates["expires_at"] = expiresAt
	}
	return tx.Model(&model.SiteCredential{}).Where("id = ?", existing.ID).Updates(updates).Error
}
