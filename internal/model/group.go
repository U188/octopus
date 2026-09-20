package model

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

type GroupMode int

const (
	GroupModeRoundRobin GroupMode = 1 // 轮询：依次循环选择渠道
	GroupModeRandom     GroupMode = 2 // 随机：每次随机选择一个渠道
	GroupModeFailover   GroupMode = 3 // 故障转移：按优先级选择，失败时降级到下一个
	GroupModeWeighted   GroupMode = 4 // 加权分配：按优权重分配流量
)

type SystemPromptMode string

const (
	SystemPromptModeOff                  SystemPromptMode = "off"
	SystemPromptModePrepend              SystemPromptMode = "prepend"
	SystemPromptModeAppend               SystemPromptMode = "append"
	SystemPromptModeOverride             SystemPromptMode = "override"
	SystemPromptMaxBytes                                  = 64_000
	SystemPromptFingerprintRulesMaxBytes                  = 64_000
	SystemPromptFingerprintRulesMaxCount                  = 256
	ConversationRewriteRulesMaxBytes                      = 64_000
	ConversationRewriteRulesMaxCount                      = 256
)

var ErrInvalidSystemPromptConfig = errors.New("invalid system prompt config")

// conversationRewriteScopeExpansion 把规则行里 [ ] 内写的作用域，展开成引擎内部使用的字段作用域。
// 引擎内部作用域固定为 user / assistant / reasoning_content 三种；这里额外接受两个「旧写法」以保证
// 历史规则不改一行也能继续生效：
//   - content           = 旧写法，等价于同时作用于 user 和 assistant（历史上二者不区分）
//   - reasoning_content = 旧写法，等价于 reasoning
//
// 前端勾选框产生的新写法为 user / assistant / reasoning，可用逗号组合，如 [user,assistant]。
var conversationRewriteScopeExpansion = map[string][]string{
	"content":           {"user", "assistant"},
	"user":              {"user"},
	"assistant":         {"assistant"},
	"reasoning":         {"reasoning_content"},
	"reasoning_content": {"reasoning_content"},
}

func ValidateSystemPromptConfig(mode SystemPromptMode, prompt string) error {
	switch mode {
	case SystemPromptModeOff:
	case SystemPromptModePrepend, SystemPromptModeAppend, SystemPromptModeOverride:
		if strings.TrimSpace(prompt) == "" {
			return fmt.Errorf("%w: prompt is required when mode is %q", ErrInvalidSystemPromptConfig, mode)
		}
	default:
		return fmt.Errorf("%w: unsupported mode %q", ErrInvalidSystemPromptConfig, mode)
	}
	if len(prompt) > SystemPromptMaxBytes {
		return fmt.Errorf("%w: prompt exceeds %d bytes", ErrInvalidSystemPromptConfig, SystemPromptMaxBytes)
	}
	return nil
}

func ValidateSystemPromptFingerprintRules(rules string) error {
	if len(rules) > SystemPromptFingerprintRulesMaxBytes {
		return fmt.Errorf("%w: fingerprint rules exceed %d bytes", ErrInvalidSystemPromptConfig, SystemPromptFingerprintRulesMaxBytes)
	}
	count := 0
	for _, raw := range strings.Split(rules, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		count++
		if _, _, err := ParseSystemPromptFingerprintRuleLine(line); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidSystemPromptConfig, err)
		}
	}
	if count > SystemPromptFingerprintRulesMaxCount {
		return fmt.Errorf("%w: fingerprint rules exceed %d entries", ErrInvalidSystemPromptConfig, SystemPromptFingerprintRulesMaxCount)
	}
	return nil
}

func ParseSystemPromptFingerprintRuleLine(line string) (string, string, error) {
	if strings.HasPrefix(line, "[") {
		end := strings.IndexByte(line, ']')
		if end <= 1 || strings.TrimSpace(line[1:end]) != "system" {
			return "", "", fmt.Errorf("fingerprint rule scope must be system")
		}
		line = strings.TrimSpace(line[end+1:])
	}
	match, replacement, hasReplacement := strings.Cut(line, "=>")
	match = strings.TrimSpace(match)
	if match == "" {
		return "", "", fmt.Errorf("fingerprint rule match text is required")
	}
	if !hasReplacement {
		replacement = ""
	}
	return match, strings.TrimSpace(replacement), nil
}

func ValidateConversationRewriteRules(rules string) error {
	if len(rules) > ConversationRewriteRulesMaxBytes {
		return fmt.Errorf("%w: conversation rewrite rules exceed %d bytes", ErrInvalidSystemPromptConfig, ConversationRewriteRulesMaxBytes)
	}
	count := 0
	for _, raw := range strings.Split(rules, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		count++
		if _, _, _, err := ParseConversationRewriteRuleLine(line); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidSystemPromptConfig, err)
		}
	}
	if count > ConversationRewriteRulesMaxCount {
		return fmt.Errorf("%w: conversation rewrite rules exceed %d entries", ErrInvalidSystemPromptConfig, ConversationRewriteRulesMaxCount)
	}
	return nil
}

func ParseConversationRewriteRuleLine(line string) (string, string, string, error) {
	if !strings.HasPrefix(line, "[") {
		return "", "", "", fmt.Errorf("conversation rewrite rule scope is required")
	}
	end := strings.IndexByte(line, ']')
	if end <= 1 {
		return "", "", "", fmt.Errorf("conversation rewrite rule scope is invalid")
	}
	rawScopes := strings.Split(line[1:end], ",")
	if len(rawScopes) == 0 {
		return "", "", "", fmt.Errorf("conversation rewrite rule scope is required")
	}
	seen := make(map[string]struct{}, len(rawScopes))
	scopes := make([]string, 0, len(rawScopes))
	for _, rawScope := range rawScopes {
		scope := strings.TrimSpace(rawScope)
		if _, ok := conversationRewriteScopeExpansion[scope]; !ok {
			return "", "", "", fmt.Errorf("unsupported conversation rewrite rule scope %q", scope)
		}
		if _, ok := seen[scope]; ok {
			continue
		}
		seen[scope] = struct{}{}
		scopes = append(scopes, scope)
	}
	match, replacement, hasReplacement := strings.Cut(strings.TrimSpace(line[end+1:]), "=>")
	match = strings.TrimSpace(match)
	if match == "" {
		return "", "", "", fmt.Errorf("conversation rewrite rule match text is required")
	}
	if !hasReplacement {
		replacement = ""
	}
	return strings.Join(scopes, ","), match, strings.TrimSpace(replacement), nil
}

// ExpandConversationRewriteScopes 返回一条规则实际影响的内部字段范围。
// 旧的 content 规则会同时作用于 user 和 assistant，保证升级后行为不变。
func ExpandConversationRewriteScopes(scope string) []string {
	result := make([]string, 0)
	seen := make(map[string]struct{})
	for _, item := range strings.Split(scope, ",") {
		for _, expanded := range conversationRewriteScopeExpansion[strings.TrimSpace(item)] {
			if _, ok := seen[expanded]; ok {
				continue
			}
			seen[expanded] = struct{}{}
			result = append(result, expanded)
		}
	}
	return result
}

type Group struct {
	ID                               int              `json:"id" gorm:"primaryKey"`
	Name                             string           `json:"name" gorm:"unique;not null"`
	Mode                             GroupMode        `json:"mode" gorm:"not null"`
	MatchRegex                       string           `json:"match_regex"`
	FirstTokenTimeOut                int              `json:"first_token_time_out"`               // 单个渠道首个Token响应超时时间(秒)
	SessionKeepTime                  int              `json:"session_keep_time"`                  // 会话保持时间(秒) 0 为禁用
	RetryEnabled                     bool             `json:"retry_enabled" gorm:"default:false"` // 启用同通道重试+透传429/503
	MaxRetries                       int              `json:"max_retries" gorm:"default:3"`       // 同通道最大重试次数(RetryEnabled启用时生效)
	SystemPromptMode                 SystemPromptMode `json:"system_prompt_mode" gorm:"type:varchar(16);not null;default:'off'"`
	SystemPrompt                     string           `json:"system_prompt" gorm:"type:text;not null"`
	SystemPromptSanitizeFingerprints bool             `json:"system_prompt_sanitize_fingerprints" gorm:"not null;default:false"`
	SystemPromptFingerprintRules     string           `json:"system_prompt_fingerprint_rules" gorm:"type:text;not null;default:''"`
	ConversationRewriteRules         string           `json:"conversation_rewrite_rules" gorm:"type:text;not null;default:''"`
	Pinned                           bool             `json:"pinned" gorm:"default:false;index"` // 置顶
	PinnedAt                         *time.Time       `json:"pinned_at,omitempty"`               // 置顶时间，置顶时写入，取消置顶时置空
	ActivePresetID                   *int             `json:"active_preset_id,omitempty"`        // 当前激活的预设ID，仅 UI 标记，不参与路由
	Items                            []GroupItem      `json:"items,omitempty" gorm:"foreignKey:GroupID"`
}

type GroupItem struct {
	ID        int    `json:"id" gorm:"primaryKey"`
	GroupID   int    `json:"group_id" gorm:"not null;index:idx_group_channel_model,unique"` // 创建时不携带此字段,更新时需要
	ChannelID int    `json:"channel_id" gorm:"not null;index:idx_group_channel_model,unique"`
	ModelName string `json:"model_name" gorm:"not null;index:idx_group_channel_model,unique"`
	Priority  int    `json:"priority"`
	Weight    int    `json:"weight"`
}

// GroupPreset 分组的路由配置预设（命名快照）
// 切换预设 = 用此快照覆盖 Group 的实时 Mode/超时/重试/regex + group_items 表
type GroupPreset struct {
	ID                int               `json:"id" gorm:"primaryKey"`
	GroupID           int               `json:"group_id" gorm:"not null;index:idx_group_preset_name,unique"`
	Name              string            `json:"name" gorm:"not null;index:idx_group_preset_name,unique"`
	Mode              GroupMode         `json:"mode" gorm:"not null"`
	MatchRegex        string            `json:"match_regex"`
	FirstTokenTimeOut int               `json:"first_token_time_out"`
	SessionKeepTime   int               `json:"session_keep_time"`
	RetryEnabled      bool              `json:"retry_enabled"`
	MaxRetries        int               `json:"max_retries"`
	Items             []GroupPresetItem `json:"items" gorm:"serializer:json;type:text"`
	CreatedAt         time.Time         `json:"created_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
}

// GroupPresetItem 预设中的渠道-模型条目（JSON 序列化为 Items 字段）
// 不含 ID/GroupID，激活时重新生成
type GroupPresetItem struct {
	ChannelID int    `json:"channel_id"`
	ModelName string `json:"model_name"`
	Priority  int    `json:"priority"`
	Weight    int    `json:"weight"`
}

// GroupUpdateRequest 分组更新请求 - 仅包含变更的数据
type GroupUpdateRequest struct {
	ID                               int                      `json:"id" binding:"required"`
	Name                             *string                  `json:"name,omitempty"`                 // 仅在名称变更时发送
	Mode                             *GroupMode               `json:"mode,omitempty"`                 // 仅在模式变更时发送
	MatchRegex                       *string                  `json:"match_regex,omitempty"`          // 仅在匹配正则变更时发送
	FirstTokenTimeOut                *int                     `json:"first_token_time_out,omitempty"` // 仅在超时变更时发送(秒)
	SessionKeepTime                  *int                     `json:"session_keep_time,omitempty"`    // 仅在会话保持时间变更时发送(秒)
	RetryEnabled                     *bool                    `json:"retry_enabled,omitempty"`        // 启用同通道重试+透传429/503
	MaxRetries                       *int                     `json:"max_retries,omitempty"`          // 同通道最大重试次数
	SystemPromptMode                 *SystemPromptMode        `json:"system_prompt_mode,omitempty"`
	SystemPrompt                     *string                  `json:"system_prompt,omitempty"`
	SystemPromptSanitizeFingerprints *bool                    `json:"system_prompt_sanitize_fingerprints,omitempty"`
	SystemPromptFingerprintRules     *string                  `json:"system_prompt_fingerprint_rules,omitempty"`
	ConversationRewriteRules         *string                  `json:"conversation_rewrite_rules,omitempty"`
	ItemsToAdd                       []GroupItemAddRequest    `json:"items_to_add,omitempty"`    // 新增的 items
	ItemsToUpdate                    []GroupItemUpdateRequest `json:"items_to_update,omitempty"` // 更新的 items (priority 变更)
	ItemsToDelete                    []int                    `json:"items_to_delete,omitempty"` // 删除的 item IDs
}

// GroupItemAddRequest 新增 item 请求
type GroupItemAddRequest struct {
	ChannelID int    `json:"channel_id" binding:"required"`
	ModelName string `json:"model_name" binding:"required"`
	Priority  int    `json:"priority,omitempty"`
	Weight    int    `json:"weight,omitempty"`
}

// GroupItemUpdateRequest 更新 item 请求
type GroupItemUpdateRequest struct {
	ID       int `json:"id" binding:"required"`
	Priority int `json:"priority,omitempty"`
	Weight   int `json:"weight,omitempty"`
}
type GroupIDAndLLMName struct {
	ChannelID int
	ModelName string
}

// GroupPresetCreateRequest 新增预设：服务端从 Group 当前实时状态取快照；
// 也用于 create-blank 和 clone 接口（均只需 Name）
type GroupPresetCreateRequest struct {
	Name string `json:"name" binding:"required"`
}

// GroupPresetUpdateRequest 直接编辑预设的 JSON 内容
// Items 为整体替换语义（非增量），nil 表示不变
// 若该预设是 active，编辑结果会同步镜像到所属 Group（live binding）
type GroupPresetUpdateRequest struct {
	Name              *string            `json:"name,omitempty"`
	Mode              *GroupMode         `json:"mode,omitempty"`
	MatchRegex        *string            `json:"match_regex,omitempty"`
	FirstTokenTimeOut *int               `json:"first_token_time_out,omitempty"`
	SessionKeepTime   *int               `json:"session_keep_time,omitempty"`
	RetryEnabled      *bool              `json:"retry_enabled,omitempty"`
	MaxRetries        *int               `json:"max_retries,omitempty"`
	Items             *[]GroupPresetItem `json:"items,omitempty"`
}

// GroupPinRequest 置顶/取消置顶
type GroupPinRequest struct {
	Pinned *bool `json:"pinned" binding:"required"`
}

type GroupAutoGroupConfig struct {
	ProjectedGlobalAutoGroup AutoGroupType          `json:"projected_global_auto_group"`
	Sources                  []GroupAutoGroupSource `json:"sources"`
}

type GroupAutoGroupSource struct {
	ChannelID          int           `json:"channel_id"`
	ChannelName        string        `json:"channel_name"`
	Enabled            bool          `json:"enabled"`
	Managed            bool          `json:"managed"`
	AutoGroup          AutoGroupType `json:"auto_group"`
	EffectiveAutoGroup AutoGroupType `json:"effective_auto_group"`
	GlobalOverride     bool          `json:"global_override"`
	ModelCount         int           `json:"model_count"`
	Models             []string      `json:"models"`
	SiteID             *int          `json:"site_id,omitempty"`
	SiteName           string        `json:"site_name,omitempty"`
	SiteAccountID      *int          `json:"site_account_id,omitempty"`
	SiteAccountName    string        `json:"site_account_name,omitempty"`
	SiteGroupKey       string        `json:"site_group_key,omitempty"`
	SiteGroupName      string        `json:"site_group_name,omitempty"`
	EndpointType       string        `json:"endpoint_type,omitempty"`
}

type GroupAutoGroupSourceUpdateRequest struct {
	ChannelID int            `json:"channel_id" binding:"required"`
	AutoGroup *AutoGroupType `json:"auto_group,omitempty"`
}

type GroupAutoGroupConfigUpdateRequest struct {
	ProjectedGlobalAutoGroup *AutoGroupType                      `json:"projected_global_auto_group,omitempty"`
	Items                    []GroupAutoGroupSourceUpdateRequest `json:"items,omitempty"`
	RunNow                   bool                                `json:"run_now"`
}

type GroupAutoGroupRunRequest struct {
	ChannelIDs []int `json:"channel_ids,omitempty"`
}
