package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/U188/octopus/internal/apperror"
	"github.com/U188/octopus/internal/model"
	"github.com/U188/octopus/internal/op"
	"github.com/U188/octopus/internal/server/middleware"
	"github.com/U188/octopus/internal/server/resp"
	"github.com/U188/octopus/internal/server/router"
	"github.com/U188/octopus/internal/task"
	"github.com/U188/octopus/internal/utils/log"
	"github.com/U188/octopus/internal/utils/safe"
	"github.com/gin-gonic/gin"
)

var projectedAutoGroupQueued atomic.Bool

func init() {
	router.NewGroupRouter("/api/v1/setting").
		Use(middleware.Auth()).
		AddRoute(
			router.NewRoute("/list", http.MethodGet).
				Handle(getSettingList),
		).
		AddRoute(
			router.NewRoute("/set", http.MethodPost).
				Use(middleware.RequireJSON()).
				Handle(setSetting),
		).
		AddRoute(
			router.NewRoute("/export", http.MethodGet).
				Handle(exportDB),
		).
		AddRoute(
			router.NewRoute("/import", http.MethodPost).
				Handle(importDB),
		).
		AddRoute(
			router.NewRoute("/dav/list", http.MethodPost).
				Use(middleware.RequireJSON()).
				Handle(listWebDAVBackups),
		).
		AddRoute(
			router.NewRoute("/dav/backup", http.MethodPost).
				Use(middleware.RequireJSON()).
				Handle(backupToWebDAV),
		).
		AddRoute(
			router.NewRoute("/dav/restore", http.MethodPost).
				Use(middleware.RequireJSON()).
				Handle(restoreFromWebDAV),
		)
}

func getSettingList(c *gin.Context) {
	settings, err := op.SettingList(c.Request.Context())
	if err != nil {
		resp.ErrorWithAppError(c, http.StatusInternalServerError, apperror.InternalError(err))
		return
	}
	resp.Success(c, settings)
}

func setSetting(c *gin.Context) {
	var setting model.Setting
	if err := c.ShouldBindJSON(&setting); err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if setting.Key == model.SettingKeyJWTSecret {
		resp.Error(c, http.StatusForbidden, "jwt secret is managed internally")
		return
	}
	if setting.Key == model.SettingKeyIPWhitelist {
		normalized, err := model.NormalizeIPWhitelist(setting.Value)
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		setting.Value = normalized
	}
	if err := setting.Validate(); err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateWebDAVSettingCandidate(c.Request.Context(), setting); err != nil {
		recordAudit(c, "setting.set", op.AuditStatusFailed, map[string]any{
			"key":   setting.Key,
			"value": redactedSettingValue(setting.Key, setting.Value),
		}, err)
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := op.SettingSetString(setting.Key, setting.Value); err != nil {
		recordAudit(c, "setting.set", op.AuditStatusFailed, map[string]any{
			"key":   setting.Key,
			"value": redactedSettingValue(setting.Key, setting.Value),
		}, err)
		resp.ErrorWithAppError(c, http.StatusInternalServerError, apperror.InternalError(err))
		return
	}
	switch setting.Key {
	case model.SettingKeyStatsSaveInterval:
		minutes, err := strconv.Atoi(setting.Value)
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		task.Update(task.TaskStatsSave, time.Duration(minutes)*time.Minute)
	case model.SettingKeyModelInfoUpdateInterval:
		hours, err := strconv.Atoi(setting.Value)
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		task.Update(string(setting.Key), time.Duration(hours)*time.Hour)
	case model.SettingKeySyncLLMInterval:
		hours, err := strconv.Atoi(setting.Value)
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		task.Update(string(setting.Key), time.Duration(hours)*time.Hour)
	case model.SettingKeySiteSyncInterval, model.SettingKeySiteCheckinInterval:
		hours, err := strconv.Atoi(setting.Value)
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		task.Update(string(setting.Key), time.Duration(hours)*time.Hour)
	case model.SettingKeyOutlierRetireInterval:
		minutes, err := strconv.Atoi(setting.Value)
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		task.Update(string(setting.Key), time.Duration(minutes)*time.Minute)
	case model.SettingKeyWebDAVAutoBackupIntervalHours:
		hours, err := strconv.Atoi(setting.Value)
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		task.Update(task.TaskWebDAVAutoBackup, time.Duration(hours)*time.Hour)
	case model.SettingKeyProjectedChannelAutoGroupEnabled:
		mode, _ := model.ParseAutoGroupSettingValue(setting.Value)
		if mode != model.AutoGroupTypeNone && projectedAutoGroupQueued.CompareAndSwap(false, true) {
			safe.Go("projected-channel-auto-group-all", func() {
				defer projectedAutoGroupQueued.Store(false)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
				defer cancel()
				if err := op.AutoGroupAllProjectedChannels(ctx); err != nil {
					log.Warnf("failed to auto group all projected channels: %v", err)
				}
			})
		}
	case model.SettingKeySingBoxEnabled, model.SettingKeySingBoxPath:
		safe.Go("proxy-sing-box-reconfigure", func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := op.ProxyRuntimeApplySettings(ctx); err != nil {
				log.Warnf("failed to reconfigure sing-box runtime: %v", err)
			}
		})
	}
	recordAudit(c, "setting.set", op.AuditStatusSuccess, map[string]any{
		"key":   setting.Key,
		"value": redactedSettingValue(setting.Key, setting.Value),
	}, nil)
	resp.Success(c, setting)
}

func validateWebDAVSettingCandidate(ctx context.Context, setting model.Setting) error {
	if setting.Key != model.SettingKeyWebDAVAutoBackupPassword &&
		setting.Key != model.SettingKeyWebDAVAutoBackupEnabled {
		return nil
	}
	if setting.Key == model.SettingKeyWebDAVAutoBackupEnabled && strings.TrimSpace(setting.Value) != "true" {
		return nil
	}
	cred := resolveStoredWebDAVCredentials(model.WebDAVCredentials{})
	switch setting.Key {
	case model.SettingKeyWebDAVAutoBackupPassword:
		cred.Password = setting.Value
	}
	if strings.TrimSpace(cred.URL) == "" || strings.TrimSpace(cred.Username) == "" || strings.TrimSpace(cred.Password) == "" {
		return nil
	}
	validateCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := op.WebDAVValidateCredentials(validateCtx, cred); err != nil {
		return err
	}
	return nil
}

func exportDB(c *gin.Context) {
	includeLogs, _ := strconv.ParseBool(c.DefaultQuery("include_logs", "false"))
	includeStats, _ := strconv.ParseBool(c.DefaultQuery("include_stats", "false"))
	format := strings.ToLower(strings.TrimSpace(c.DefaultQuery("format", "json")))
	if format != "json" && format != "zip" {
		resp.Error(c, http.StatusBadRequest, "invalid format")
		return
	}

	if format == "zip" {
		filename := "octopus-export-" + time.Now().Format("20060102150405") + ".zip"
		c.Header("Content-Type", "application/zip")
		c.Header("Content-Disposition", "attachment; filename=\""+filename+"\"")
		wrapper := &countingResponseWriter{ResponseWriter: c.Writer}
		if err := op.DBExportZip(c.Request.Context(), wrapper, includeLogs, includeStats); err != nil {
			recordAuditFailure(c, "database.export", map[string]any{
				"format":        format,
				"include_logs":  includeLogs,
				"include_stats": includeStats,
			}, err)
			if wrapper.bytesWritten == 0 {
				c.Header("Content-Type", "application/json")
				c.Header("Content-Disposition", "")
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"code": http.StatusInternalServerError, "message": err.Error()})
				return
			}
			// Headers already sent; we can't switch to a JSON error. Log it and
			// let the client surface the truncated download.
			log.Warnf("zip export failed mid-stream: %v", err)
			return
		}
		recordAuditSuccess(c, "database.export", map[string]any{
			"format":        format,
			"include_logs":  includeLogs,
			"include_stats": includeStats,
		})
		return
	}

	dump, err := op.DBExportAll(c.Request.Context(), includeLogs, includeStats)
	if err != nil {
		recordAuditFailure(c, "database.export", map[string]any{
			"format":        format,
			"include_logs":  includeLogs,
			"include_stats": includeStats,
		}, err)
		resp.ErrorWithAppError(c, http.StatusInternalServerError, apperror.InternalError(err))
		return
	}

	c.Header("Content-Type", "application/json")
	c.Header("Content-Disposition", "attachment; filename=\"octopus-export-"+time.Now().Format("20060102150405")+".json\"")
	recordAuditSuccess(c, "database.export", map[string]any{
		"format":        format,
		"include_logs":  includeLogs,
		"include_stats": includeStats,
	})
	c.JSON(http.StatusOK, dump)
}

func importDB(c *gin.Context) {
	var dump model.DBDump

	contentType := c.GetHeader("Content-Type")
	multipart := strings.Contains(contentType, "multipart/form-data")
	limitRequestBody(c, maxDatabaseImportBytes, multipart)
	if multipart {
		fh, err := c.FormFile("file")
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				resp.Error(c, http.StatusRequestEntityTooLarge, "database import file too large")
				return
			}
			resp.Error(c, http.StatusBadRequest, "missing upload file field 'file'")
			return
		}
		if fh.Size > maxDatabaseImportBytes {
			resp.Error(c, http.StatusRequestEntityTooLarge, "database import file too large")
			return
		}
		f, err := fh.Open()
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		defer f.Close()
		body, err := readUploadPayload(f, maxDatabaseImportBytes)
		if err != nil {
			if errors.Is(err, errUploadTooLarge) {
				resp.Error(c, http.StatusRequestEntityTooLarge, "database import file too large")
				return
			}
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		if err := decodeDBDump(body, &dump); err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		body, err := readUploadPayload(c.Request.Body, maxDatabaseImportBytes)
		if err != nil {
			if errors.Is(err, errUploadTooLarge) {
				resp.Error(c, http.StatusRequestEntityTooLarge, "database import payload too large")
				return
			}
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		if err := decodeDBDump(body, &dump); err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
	}

	result, err := op.DBImportIncremental(c.Request.Context(), &dump)
	if err != nil {
		recordAudit(c, "database.import", op.AuditStatusFailed, nil, err)
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	if err := op.InitCache(); err != nil {
		log.Warnf("cache refresh after import failed: %v", err)
	}

	recordAudit(c, "database.import", op.AuditStatusSuccess, map[string]any{
		"rows_affected": result.RowsAffected,
	}, nil)
	resp.Success(c, result)
}

func listWebDAVBackups(c *gin.Context) {
	var req model.WebDAVBackupListRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	req.WebDAVCredentials = resolveStoredWebDAVCredentials(req.WebDAVCredentials)
	files, err := op.WebDAVBackupList(c.Request.Context(), req.WebDAVCredentials)
	if err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	resp.Success(c, files)
}

func backupToWebDAV(c *gin.Context) {
	var req model.WebDAVBackupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	req.WebDAVCredentials = resolveStoredWebDAVCredentials(req.WebDAVCredentials)
	result, err := op.WebDAVBackupSQLite(c.Request.Context(), req)
	if err != nil {
		recordAudit(c, "webdav.backup", op.AuditStatusFailed, map[string]any{
			"filename": strings.TrimSpace(req.Filename),
		}, err)
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	recordAudit(c, "webdav.backup", op.AuditStatusSuccess, map[string]any{
		"filename": result.Filename,
		"size":     result.Size,
	}, nil)
	resp.Success(c, result)
}

func restoreFromWebDAV(c *gin.Context) {
	var req model.WebDAVRestoreRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	req.WebDAVCredentials = resolveStoredWebDAVCredentials(req.WebDAVCredentials)
	result, err := op.WebDAVRestoreSQLite(c.Request.Context(), req)
	if err != nil {
		recordAudit(c, "webdav.restore", op.AuditStatusFailed, map[string]any{
			"filename": strings.TrimSpace(req.Filename),
		}, err)
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	recordAudit(c, "webdav.restore", op.AuditStatusSuccess, map[string]any{
		"filename":         result.Filename,
		"size":             result.Size,
		"restart_required": result.RestartRequired,
	}, nil)
	resp.Success(c, result)
}

func resolveStoredWebDAVCredentials(cred model.WebDAVCredentials) model.WebDAVCredentials {
	if strings.TrimSpace(cred.URL) == "" {
		if value, err := op.SettingGetString(model.SettingKeyWebDAVAutoBackupURL); err == nil {
			cred.URL = value
		}
	}
	if strings.TrimSpace(cred.Username) == "" {
		if value, err := op.SettingGetString(model.SettingKeyWebDAVAutoBackupUsername); err == nil {
			cred.Username = value
		}
	}
	if cred.Password == "" {
		if value, err := op.SettingGetString(model.SettingKeyWebDAVAutoBackupPassword); err == nil {
			cred.Password = value
		}
	}
	return cred
}

func decodeDBDump(body []byte, dump *model.DBDump) error {
	if dump == nil {
		return json.Unmarshal(body, &struct{}{})
	}

	if err := json.Unmarshal(body, dump); err != nil {
		return err
	}

	if dump.Version == 0 &&
		len(dump.Channels) == 0 &&
		len(dump.Sites) == 0 &&
		len(dump.SiteAccounts) == 0 &&
		len(dump.SiteCredentials) == 0 &&
		len(dump.SiteUserGroups) == 0 &&
		len(dump.SiteModels) == 0 &&
		len(dump.SiteChannelBindings) == 0 &&
		len(dump.Groups) == 0 &&
		len(dump.GroupItems) == 0 &&
		len(dump.Settings) == 0 &&
		len(dump.APIKeys) == 0 &&
		len(dump.LLMInfos) == 0 &&
		len(dump.RelayLogs) == 0 &&
		len(dump.StatsDaily) == 0 &&
		len(dump.StatsHourly) == 0 &&
		len(dump.StatsTotal) == 0 &&
		len(dump.StatsChannel) == 0 &&
		len(dump.StatsModel) == 0 &&
		len(dump.StatsAPIKey) == 0 {
		var wrapper struct {
			Code    int             `json:"code"`
			Message string          `json:"message"`
			Data    json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(body, &wrapper); err == nil && len(wrapper.Data) > 0 {
			return json.Unmarshal(wrapper.Data, dump)
		}
	}

	return nil
}

// countingResponseWriter wraps gin.ResponseWriter to track whether the body
// has started, so callers can choose to emit a JSON error if the underlying
// stream failed before any bytes were committed.
type countingResponseWriter struct {
	gin.ResponseWriter
	bytesWritten int64
}

func (w *countingResponseWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.bytesWritten += int64(n)
	return n, err
}

func (w *countingResponseWriter) WriteString(s string) (int, error) {
	n, err := w.ResponseWriter.WriteString(s)
	w.bytesWritten += int64(n)
	return n, err
}
