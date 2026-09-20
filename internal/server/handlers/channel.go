package handlers

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/U188/octopus/internal/apperror"
	"github.com/U188/octopus/internal/helper"
	"github.com/U188/octopus/internal/model"
	"github.com/U188/octopus/internal/op"
	"github.com/U188/octopus/internal/relay"
	"github.com/U188/octopus/internal/server/middleware"
	"github.com/U188/octopus/internal/server/resp"
	"github.com/U188/octopus/internal/server/router"
	"github.com/U188/octopus/internal/task"
	"github.com/U188/octopus/internal/utils/safe"
	"github.com/gin-gonic/gin"
)

func init() {
	router.NewGroupRouter("/api/v1/channel").
		Use(middleware.Auth()).
		Use(middleware.RequireJSON()).
		AddRoute(
			router.NewRoute("/list", http.MethodGet).
				Handle(listChannel),
		).
		AddRoute(
			router.NewRoute("/create", http.MethodPost).
				Handle(createChannel),
		).
		AddRoute(
			router.NewRoute("/update", http.MethodPost).
				Handle(updateChannel),
		).
		AddRoute(
			router.NewRoute("/enable", http.MethodPost).
				Handle(enableChannel),
		).
		AddRoute(
			router.NewRoute("/recover-outlier", http.MethodPost).
				Handle(recoverOutlierChannel),
		).
		AddRoute(
			router.NewRoute("/responses-tool-auto-denylist/clear", http.MethodPost).
				Handle(clearResponsesToolAutoDenylist),
		).
		AddRoute(
			router.NewRoute("/delete/:id", http.MethodDelete).
				Handle(deleteChannel),
		).
		AddRoute(
			router.NewRoute("/fetch-model", http.MethodPost).
				Handle(fetchModel),
		).
		AddRoute(
			router.NewRoute("/test-conversation", http.MethodPost).
				Handle(testChannelConversation),
		)
	router.NewGroupRouter("/api/v1/channel").
		Use(middleware.Auth()).
		AddRoute(
			router.NewRoute("/sync", http.MethodPost).
				Handle(syncChannel),
		).
		AddRoute(
			router.NewRoute("/last-sync-time", http.MethodGet).
				Handle(getLastSyncTime),
		)
}

func testChannelConversation(c *gin.Context) {
	var req struct {
		ChannelID int    `json:"channel_id" binding:"required"`
		Model     string `json:"model" binding:"required"`
		Greeting  string `json:"greeting" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.InvalidJSON(c)
		return
	}
	channel, err := op.ChannelGet(req.ChannelID, c.Request.Context())
	if err != nil {
		resp.Error(c, http.StatusNotFound, "channel not found")
		return
	}
	result, err := relay.TestChannelConversation(c.Request.Context(), channel, req.Model, req.Greeting)
	if err != nil {
		resp.Error(c, http.StatusBadGateway, err.Error())
		return
	}
	resp.Success(c, result)
}

func listChannel(c *gin.Context) {
	channels, err := op.ChannelList(c.Request.Context())
	if err != nil {
		resp.ErrorWithAppError(c, http.StatusInternalServerError, apperror.InternalError(err))
		return
	}
	channelIDs := make([]int, 0, len(channels))
	for _, channel := range channels {
		channelIDs = append(channelIDs, channel.ID)
	}
	bindingMap, err := op.SiteChannelBindingMapByChannelIDs(channelIDs, c.Request.Context())
	if err != nil {
		resp.ErrorWithAppError(c, http.StatusInternalServerError, apperror.InternalError(err))
		return
	}
	for i, channel := range channels {
		stats := op.StatsChannelGet(channel.ID)
		channels[i].Stats = &stats
		if binding, ok := bindingMap[channel.ID]; ok {
			channels[i].Managed = true
			channels[i].ManagedSource = &model.ManagedChannelSource{
				SiteID:          binding.SiteID,
				SiteAccountID:   binding.SiteAccountID,
				SiteUserGroupID: binding.SiteUserGroupID,
				GroupKey:        binding.GroupKey,
			}
		}
	}
	resp.Success(c, channels)
}

func createChannel(c *gin.Context) {
	var channel model.Channel
	if err := c.ShouldBindJSON(&channel); err != nil {
		resp.InvalidJSON(c)
		return
	}
	if channel.ProxyMode == "" {
		channel.ProxyMode = model.ProxyUsageModeDirect
	}
	if err := channel.ProxyMode.Validate(false); err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if channel.ProxyMode == model.ProxyUsageModePool && (channel.ProxyConfigID == nil || *channel.ProxyConfigID <= 0) {
		resp.Error(c, http.StatusBadRequest, "proxy config id is required when proxy mode is pool")
		return
	}
	if channel.ProxyMode == model.ProxyUsageModePool {
		if _, err := op.ProxyURLForConfig(*channel.ProxyConfigID, c.Request.Context()); err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
	}
	if channel.ProxyMode != model.ProxyUsageModePool {
		channel.ProxyConfigID = nil
	}
	if err := op.ChannelCreate(&channel, c.Request.Context()); err != nil {
		recordAuditFailure(c, "channel.create", map[string]any{
			"name": channel.Name,
			"type": channel.Type,
		}, err)
		resp.ErrorWithAppError(c, http.StatusInternalServerError, channelError(codeChannelCreateFailed, "channel create failed", err))
		return
	}
	stats := op.StatsChannelGet(channel.ID)
	channel.Stats = &stats
	createdChannel := channel
	safe.Go("channel-create-postprocess", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		modelStr := createdChannel.Model + "," + createdChannel.CustomModel
		modelArray := strings.Split(modelStr, ",")
		helper.LLMPriceAddToDB(modelArray, ctx)
		helper.ChannelBaseUrlDelayUpdate(&createdChannel, ctx)
		helper.ChannelAutoGroup(&createdChannel, ctx)
	})
	recordAuditSuccess(c, "channel.create", map[string]any{
		"id":   channel.ID,
		"name": channel.Name,
		"type": channel.Type,
	})
	resp.Success(c, channel)
}

func updateChannel(c *gin.Context) {
	var req model.ChannelUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.InvalidJSON(c)
		return
	}
	channel, err := op.ChannelUpdate(&req, c.Request.Context())
	if err != nil {
		recordAuditFailure(c, "channel.update", map[string]any{
			"id": req.ID,
		}, err)
		resp.ErrorWithAppError(c, http.StatusInternalServerError, channelError(codeChannelUpdateFailed, "channel update failed", err))
		return
	}
	stats := op.StatsChannelGet(channel.ID)
	channel.Stats = &stats
	updatedChannel := *channel
	safe.Go("channel-update-postprocess", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		modelStr := updatedChannel.Model + "," + updatedChannel.CustomModel
		modelArray := strings.Split(modelStr, ",")
		helper.LLMPriceAddToDB(modelArray, ctx)
		helper.ChannelBaseUrlDelayUpdate(&updatedChannel, ctx)
		helper.ChannelAutoGroup(&updatedChannel, ctx)
	})
	recordAuditSuccess(c, "channel.update", map[string]any{
		"id":   channel.ID,
		"name": channel.Name,
		"type": channel.Type,
	})
	resp.Success(c, channel)
}

func enableChannel(c *gin.Context) {
	var request struct {
		ID      int  `json:"id"`
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		resp.InvalidJSON(c)
		return
	}
	if err := op.ChannelEnabled(request.ID, request.Enabled, c.Request.Context()); err != nil {
		recordAuditFailure(c, "channel.enable", map[string]any{
			"id":      request.ID,
			"enabled": request.Enabled,
		}, err)
		resp.ErrorWithAppError(c, http.StatusInternalServerError, channelError(codeChannelUpdateFailed, "channel update failed", err))
		return
	}
	recordAuditSuccess(c, "channel.enable", map[string]any{
		"id":      request.ID,
		"enabled": request.Enabled,
	})
	resp.Success(c, nil)
}

func recoverOutlierChannel(c *gin.Context) {
	var request struct {
		ID int `json:"id"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		resp.InvalidJSON(c)
		return
	}
	if _, managed, err := op.ChannelManagedBinding(request.ID, c.Request.Context()); err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	} else if !managed {
		resp.Error(c, http.StatusBadRequest, "only managed site channels can be recovered")
		return
	}
	if err := op.SiteChannelOutlierRecover(request.ID, c.Request.Context()); err != nil {
		recordAuditFailure(c, "channel.outlier.recover", map[string]any{"id": request.ID}, err)
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	recordAuditSuccess(c, "channel.outlier.recover", map[string]any{"id": request.ID})
	resp.Success(c, nil)
}

func clearResponsesToolAutoDenylist(c *gin.Context) {
	var request struct {
		ID int `json:"id"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		resp.InvalidJSON(c)
		return
	}
	if err := op.ChannelClearResponsesToolAutoDenylist(request.ID, c.Request.Context()); err != nil {
		recordAuditFailure(c, "channel.responses_tool_auto_denylist.clear", map[string]any{
			"id": request.ID,
		}, err)
		resp.ErrorWithAppError(c, http.StatusInternalServerError, channelError(codeChannelUpdateFailed, "channel update failed", err))
		return
	}
	recordAuditSuccess(c, "channel.responses_tool_auto_denylist.clear", map[string]any{
		"id": request.ID,
	})
	resp.Success(c, nil)
}

func deleteChannel(c *gin.Context) {
	id := c.Param("id")
	idNum, err := strconv.Atoi(id)
	if err != nil {
		resp.InvalidParam(c)
		return
	}
	if err := op.ChannelDel(idNum, c.Request.Context()); err != nil {
		recordAuditFailure(c, "channel.delete", map[string]any{
			"id": idNum,
		}, err)
		resp.ErrorWithAppError(c, http.StatusInternalServerError, channelError(codeChannelDeleteFailed, "channel delete failed", err))
		return
	}
	recordAuditSuccess(c, "channel.delete", map[string]any{
		"id": idNum,
	})
	resp.Success(c, nil)
}
func fetchModel(c *gin.Context) {
	var request model.Channel
	if err := c.ShouldBindJSON(&request); err != nil {
		resp.InvalidJSON(c)
		return
	}
	models, err := helper.FetchModels(c.Request.Context(), request)
	if err != nil {
		resp.ErrorWithAppError(c, http.StatusInternalServerError, channelError(codeChannelFetchModelsFailed, "channel fetch models failed", err))
		return
	}
	resp.Success(c, models)
}

func syncChannel(c *gin.Context) {
	task.SyncModelsTask()
	recordAuditSuccess(c, "channel.sync_models", nil)
	resp.Success(c, nil)
}

func getLastSyncTime(c *gin.Context) {
	time := task.GetLastSyncModelsTime()
	resp.Success(c, time)
}
