package master

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

const (
	logExportRows = 10000
	logExportSize = 32 << 20
	logExportTTL  = 15 * time.Minute
)

type logExportStatus struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Rows     int    `json:"rows"`
	Partial  bool   `json:"partial,omitempty"`
	Error    string `json:"error,omitempty"`
	Download string `json:"download,omitempty"`
}

type logExport struct {
	logExportStatus
	owner   [sha256.Size]byte
	expires time.Time
	data    []byte
}

func logExportOwner(r *http.Request) [sha256.Size]byte {
	session, _ := r.Cookie("ngp_session") // The route requires a valid session.
	return sha256.Sum256([]byte(session.Value))
}

func (s *Server) startLogExport(_ http.ResponseWriter, r *http.Request) (any, error) {
	in, nodes, err := s.parseLogQuery(r)
	if err != nil {
		return nil, err
	}
	in.Follow, in.Page, in.Stats = false, true, false
	in.Positions = nil
	in.Limit = protocol.MaxLogPageEntries
	if in.Until.IsZero() {
		in.Until = time.Now().UTC()
	}
	if !in.Until.After(in.Since) {
		return nil, problem(400, "日志导出时间范围无效")
	}
	s.logMu.Lock()
	if s.logExports == nil {
		s.logExports = make(map[string]*logExport)
	}
	var active int
	var oldest *logExport
	for key, job := range s.logExports {
		switch {
		case job.Status == "running":
			active++
		case time.Now().After(job.expires):
			delete(s.logExports, key)
		case oldest == nil || job.expires.Before(oldest.expires):
			oldest = job
		}
	}
	if active >= 2 {
		s.logMu.Unlock()
		return nil, problem(429, "请等待正在导出的日志")
	}
	if len(s.logExports) >= 4 && oldest != nil {
		delete(s.logExports, oldest.ID)
	}
	status := logExportStatus{ID: id(), Status: "running"}
	job := &logExport{logExportStatus: status, owner: logExportOwner(r)}
	s.logExports[job.ID] = job
	s.logMu.Unlock()
	go s.runLogExport(in, nodes, job)
	return status, nil
}

func (s *Server) logExportStatus(_ http.ResponseWriter, r *http.Request) (any, error) {
	status, _, err := s.findLogExport(r)
	return status, err
}

func (s *Server) downloadLogExport(w http.ResponseWriter, r *http.Request) (any, error) {
	status, data, err := s.findLogExport(r)
	if err != nil {
		return nil, err
	}
	if status.Status != "completed" {
		return nil, problem(409, "日志导出尚未完成")
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="super-ngp-logs.csv"`)
	http.ServeContent(w, r, "super-ngp-logs.csv", time.Time{}, bytes.NewReader(data))
	return nil, nil
}

func (s *Server) findLogExport(r *http.Request) (logExportStatus, []byte, error) {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	job := s.logExports[r.PathValue("id")]
	if job == nil || job.owner != logExportOwner(r) {
		return logExportStatus{}, nil, problem(404, "日志导出任务不存在或已过期")
	}
	if job.Status != "running" && time.Now().After(job.expires) {
		delete(s.logExports, job.ID)
		return logExportStatus{}, nil, problem(404, "日志导出任务不存在或已过期")
	}
	return job.logExportStatus, job.data, nil
}

func (s *Server) runLogExport(in logQueryInput, nodes []Node, job *logExport) {
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Minute)
	defer cancel()
	var data bytes.Buffer
	data.WriteString("\ufeff")
	writer := csv.NewWriter(&data)
	_ = writer.Write([]string{"时间", "类型", "机器", "域名", "方法", "请求路径", "状态码", "耗时 ms", "响应字节", "客户端 IP", "上游", "Request ID", "封禁规则", "消息"})
	var rows int
	var partial, more bool
	var failure string
	for i := 0; i < 160 && rows < logExportRows && ctx.Err() == nil; i++ {
		page := s.queryLogs(ctx, in, nodes)
		if i == 0 && len(nodes) > 0 && len(page.Missing) == len(nodes) {
			failure = page.Missing[0].Error
			break
		}
		more = page.More
		partial = partial || page.Partial
		for _, row := range page.Entries {
			if rows >= logExportRows {
				more = true
				break
			}
			_ = writer.Write([]string{
				row.Time.UTC().Format(time.RFC3339Nano), row.Kind, logCSVField(row.NodeID), logCSVField(row.Host),
				logCSVField(row.Method), logCSVField(row.Path), strconv.Itoa(row.Status),
				strconv.FormatFloat(row.DurationMS, 'f', -1, 64), strconv.FormatInt(row.Bytes, 10),
				logCSVField(row.Client), logCSVField(row.Upstream), logCSVField(row.RequestID),
				logCSVField(row.BlockedBy), logCSVField(row.Message),
			})
			rows++
		}
		writer.Flush()
		s.logMu.Lock()
		job.Rows = rows
		s.logMu.Unlock()
		if !more || data.Len() >= logExportSize {
			break
		}
		in.Positions = page.Positions
	}
	writer.Flush()
	s.logMu.Lock()
	defer s.logMu.Unlock()
	job.Rows = rows
	job.expires = time.Now().Add(logExportTTL)
	if failure != "" {
		job.Status, job.Error = "failed", failure
		return
	}
	job.Status, job.Partial, job.data = "completed", partial || more || ctx.Err() != nil, data.Bytes()
	job.Download = "/api/logs/export/" + job.ID + "/download"
	jobID := job.ID
	time.AfterFunc(logExportTTL, func() {
		s.logMu.Lock()
		defer s.logMu.Unlock()
		if current := s.logExports[jobID]; current != nil && time.Now().After(current.expires) {
			delete(s.logExports, jobID)
		}
	})
}

func logCSVField(value string) string {
	trimmed := strings.TrimSpace(value)
	if strings.HasPrefix(value, "\t") || strings.HasPrefix(value, "\r") || strings.HasPrefix(value, "\n") ||
		trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + value
	}
	return value
}
