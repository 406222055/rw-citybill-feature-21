package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type OrderStatus string

const (
	StatusDraft     OrderStatus = "draft"
	StatusSettled   OrderStatus = "settled"
	StatusPaid      OrderStatus = "paid"
	StatusCancelled OrderStatus = "cancelled"
)

type Order struct {
	ID               string      `json:"id"`
	OrderNo          string      `json:"orderNo"`
	CustomerName     string      `json:"customerName"`
	Origin           string      `json:"origin"`
	Destination      string      `json:"destination"`
	VehicleType      string      `json:"vehicleType"`
	DistanceKM       float64     `json:"distanceKm"`
	WeightKG         float64     `json:"weightKg"`
	Urgent           bool        `json:"urgent"`
	Remark           string      `json:"remark"`
	BaseFee          int         `json:"baseFee"`
	DistanceFee      int         `json:"distanceFee"`
	WeightFee        int         `json:"weightFee"`
	UrgentFee        int         `json:"urgentFee"`
	TotalFee         int         `json:"totalFee"`
	Status           OrderStatus `json:"status"`
	SettlementID     string      `json:"settlementId,omitempty"`
	CreatedAt        time.Time   `json:"createdAt"`
	SettledAt        *time.Time  `json:"settledAt,omitempty"`
	PaidAt           *time.Time  `json:"paidAt,omitempty"`
	CancelledAt      *time.Time  `json:"cancelledAt,omitempty"`
	PaymentMethod    string      `json:"paymentMethod,omitempty"`
	SettlementRemark string      `json:"settlementRemark,omitempty"`
}

type Settlement struct {
	ID             string     `json:"id"`
	SettlementNo   string     `json:"settlementNo"`
	OrderID        string     `json:"orderId"`
	OrderNo        string     `json:"orderNo"`
	CustomerName   string     `json:"customerName"`
	ReceivableFee  int        `json:"receivableFee"`
	PaidFee        int        `json:"paidFee"`
	OutstandingFee int        `json:"outstandingFee"`
	DueDate        *time.Time `json:"dueDate,omitempty"`
	Overdue        bool       `json:"overdue"`
	OverdueAt      *time.Time `json:"overdueAt,omitempty"`
	OverdueDays    int        `json:"overdueDays"`
	Status         string     `json:"status"`
	CreatedAt      time.Time  `json:"createdAt"`
	PaidAt         *time.Time `json:"paidAt,omitempty"`
	PaymentMethod  string     `json:"paymentMethod,omitempty"`
	Remark         string     `json:"remark,omitempty"`
}

type AuditLog struct {
	ID        string    `json:"id"`
	OrderID   string    `json:"orderId"`
	Action    string    `json:"action"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"createdAt"`
}

type CollectionRecord struct {
	ID           string    `json:"id"`
	SettlementID string    `json:"settlementId"`
	Content      string    `json:"content"`
	Operator     string    `json:"operator"`
	CreatedAt    time.Time `json:"createdAt"`
}

type CustomerTerm struct {
	CustomerName    string `json:"customerName"`
	PaymentTermDays int    `json:"paymentTermDays"`
}

type StoreData struct {
	Orders            []Order            `json:"orders"`
	Settlements       []Settlement       `json:"settlements"`
	AuditLogs         []AuditLog         `json:"auditLogs"`
	CollectionRecords []CollectionRecord `json:"collectionRecords"`
	CustomerTerms     []CustomerTerm     `json:"customerTerms"`
}

type App struct {
	mu       sync.Mutex
	dataFile string
	data     StoreData
}

type createOrderRequest struct {
	CustomerName string  `json:"customerName"`
	Origin       string  `json:"origin"`
	Destination  string  `json:"destination"`
	VehicleType  string  `json:"vehicleType"`
	DistanceKM   float64 `json:"distanceKm"`
	WeightKG     float64 `json:"weightKg"`
	Urgent       bool    `json:"urgent"`
	Remark       string  `json:"remark"`
}

type settleRequest struct {
	Remark          string `json:"remark"`
	DueDate         string `json:"dueDate"`
	PaymentTermDays int    `json:"paymentTermDays"`
}

type payRequest struct {
	PaymentMethod string `json:"paymentMethod"`
	PaidAmount    int    `json:"paidAmount"`
}

type collectionRequest struct {
	Content  string `json:"content"`
	Operator string `json:"operator"`
}

func main() {
	dataFile := os.Getenv("CITY_BILLING_DATA")
	if dataFile == "" {
		dataFile = filepath.Join(".", "data.json")
	}

	app := &App{dataFile: dataFile}
	if err := app.load(); err != nil {
		log.Fatalf("load data: %v", err)
	}

	go app.startOverdueChecker()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/overview", app.handleOverview)
	mux.HandleFunc("/api/orders", app.handleOrders)
	mux.HandleFunc("/api/orders/", app.handleOrderAction)
	mux.HandleFunc("/api/settlements", app.handleSettlements)
	mux.HandleFunc("/api/settlements/", app.handleSettlementAction)
	mux.HandleFunc("/api/audit-logs", app.handleAuditLogs)
	mux.HandleFunc("/api/collections", app.handleCollections)
	mux.HandleFunc("/api/collections/", app.handleCollectionAction)
	mux.HandleFunc("/api/customer-term", app.handleCustomerTerm)

	exePath, err := os.Executable()
	if err != nil {
		log.Fatalf("resolve executable path: %v", err)
	}
	frontendDir := filepath.Clean(filepath.Join(filepath.Dir(exePath), "..", "frontend"))
	mux.Handle("/", http.FileServer(http.Dir(frontendDir)))

	addr := "127.0.0.1:8327"
	log.Printf("city billing service listening on http://%s", addr)
	if err := http.ListenAndServe(addr, withCORS(mux)); err != nil {
		log.Fatal(err)
	}
}

func (a *App) startOverdueChecker() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		a.checkAndMarkOverdue()
	}
}

func (a *App) checkAndMarkOverdue() {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := time.Now()
	changed := false
	for i := range a.data.Settlements {
		s := &a.data.Settlements[i]
		if s.Status == "paid" || s.Overdue {
			continue
		}
		if s.DueDate == nil {
			continue
		}
		if now.After(*s.DueDate) && s.OutstandingFee > 0 {
			s.Overdue = true
			overdueAt := now
			s.OverdueAt = &overdueAt
			orderIdx := a.findOrderIndex(s.OrderID)
			if orderIdx >= 0 {
				a.appendAuditLocked(s.OrderID, "overdue",
					fmt.Sprintf("结算单 %s 已逾期，应收 %s，欠 %s",
						s.SettlementNo,
						moneyStr(s.ReceivableFee),
						moneyStr(s.OutstandingFee)))
			}
			changed = true
		}
	}
	if changed {
		_ = a.saveLocked()
	}
}

func (a *App) load() error {
	a.mu.Lock()
	defer a.mu.Unlock()

	content, err := os.ReadFile(a.dataFile)
	if errors.Is(err, os.ErrNotExist) {
		now := time.Now()
		a.data = StoreData{
			Orders: []Order{
				newSeedOrder("ORD-20260619-001", "星河便利店", "成都高新区仓", "天府三街门店", "van", 18.4, 320, false, now.Add(-3*time.Hour)),
				newSeedOrder("ORD-20260619-002", "锦城生鲜", "龙泉分拨中心", "春熙路前置仓", "truck", 31.2, 860, true, now.Add(-90*time.Minute)),
			},
			Settlements:       []Settlement{},
			AuditLogs:         []AuditLog{},
			CollectionRecords: []CollectionRecord{},
		}
		for i := range a.data.Orders {
			a.data.Orders[i].ID = newID("ord")
			a.data.AuditLogs = append(a.data.AuditLogs, AuditLog{
				ID:        newID("log"),
				OrderID:   a.data.Orders[i].ID,
				Action:    "seed",
				Message:   "初始化演示订单",
				CreatedAt: a.data.Orders[i].CreatedAt,
			})
		}
		return a.saveLocked()
	}
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(content))) == 0 {
		a.data = StoreData{}
		return nil
	}
	return json.Unmarshal(content, &a.data)
}

func newSeedOrder(orderNo, customer, origin, destination, vehicle string, distance, weight float64, urgent bool, createdAt time.Time) Order {
	order := Order{
		OrderNo:      orderNo,
		CustomerName: customer,
		Origin:       origin,
		Destination:  destination,
		VehicleType:  vehicle,
		DistanceKM:   distance,
		WeightKG:     weight,
		Urgent:       urgent,
		Status:       StatusDraft,
		CreatedAt:    createdAt,
		Remark:       "种子演示数据",
	}
	applyPricing(&order)
	return order
}

func (a *App) handleOverview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	var totalOrders, draftOrders, settledOrders, paidOrders, cancelledOrders int
	var receivable, paid int
	var overdueCount, overdueOver30Count int
	var overdueFee, overdueOver30Fee int
	var within7, within30, over30, over90 int

	now := time.Now()
	for _, order := range a.data.Orders {
		totalOrders++
		switch order.Status {
		case StatusDraft:
			draftOrders++
			receivable += order.TotalFee
		case StatusSettled:
			settledOrders++
			receivable += order.TotalFee
		case StatusPaid:
			paidOrders++
			paid += order.TotalFee
		case StatusCancelled:
			cancelledOrders++
		}
	}
	for _, s := range a.data.Settlements {
		if s.Status == "paid" {
			continue
		}
		if s.Overdue {
			overdueCount++
			overdueFee += s.OutstandingFee
			days := 0
			if s.OverdueAt != nil {
				days = int(now.Sub(*s.OverdueAt).Hours() / 24)
			} else if s.DueDate != nil {
				days = int(now.Sub(*s.DueDate).Hours() / 24)
			}
			if days > 30 {
				overdueOver30Count++
				overdueOver30Fee += s.OutstandingFee
			}
		}
		if s.DueDate != nil {
			daysToDue := int(s.DueDate.Sub(now).Hours() / 24)
			if s.Overdue {
				daysOverdue := int(now.Sub(*s.DueDate).Hours() / 24)
				switch {
				case daysOverdue > 90:
					over90 += s.OutstandingFee
				case daysOverdue > 30:
					over30 += s.OutstandingFee
				case daysOverdue > 7:
					within30 += s.OutstandingFee
				default:
					within7 += s.OutstandingFee
				}
			} else {
				if daysToDue <= 7 {
					within7 += s.OutstandingFee
				} else if daysToDue <= 30 {
					within30 += s.OutstandingFee
				}
			}
		} else {
			within30 += s.OutstandingFee
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"totalOrders":        totalOrders,
		"draftOrders":        draftOrders,
		"settledOrders":      settledOrders,
		"paidOrders":         paidOrders,
		"cancelledOrders":    cancelledOrders,
		"receivableFee":      receivable,
		"paidFee":            paid,
		"overdueCount":       overdueCount,
		"overdueFee":         overdueFee,
		"overdueOver30Count": overdueOver30Count,
		"overdueOver30Fee":   overdueOver30Fee,
		"agingWithin7":       within7,
		"agingWithin30":      within30,
		"agingOver30":        over30,
		"agingOver90":        over90,
	})
}

func (a *App) handleOrders(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.mu.Lock()
		orders := append([]Order(nil), a.data.Orders...)
		a.mu.Unlock()
		sort.Slice(orders, func(i, j int) bool {
			return orders[i].CreatedAt.After(orders[j].CreatedAt)
		})
		writeJSON(w, http.StatusOK, orders)
	case http.MethodPost:
		var req createOrderRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "请求体不是有效 JSON")
			return
		}
		order, err := buildOrder(req)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		a.mu.Lock()
		a.data.Orders = append(a.data.Orders, order)
		a.appendAuditLocked(order.ID, "create", "创建订单并完成自动计费")
		err = a.saveLocked()
		a.mu.Unlock()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "保存订单失败")
			return
		}
		writeJSON(w, http.StatusCreated, order)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *App) handleOrderAction(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/orders/"), "/")
	if len(parts) != 2 {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	id, action := parts[0], parts[1]
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	switch action {
	case "settle":
		var req settleRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		a.settleOrder(w, id, req.Remark, req.DueDate, req.PaymentTermDays)
	case "pay":
		var req payRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		a.payOrder(w, id, req.PaymentMethod, req.PaidAmount)
	case "cancel":
		a.cancelOrder(w, id)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func (a *App) handleSettlementAction(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/settlements/"), "/")
	if len(parts) != 2 || parts[1] != "detail" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	id := parts[0]
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	var set *Settlement
	for i := range a.data.Settlements {
		if a.data.Settlements[i].ID == id {
			s := a.data.Settlements[i]
			set = &s
			break
		}
	}
	if set == nil {
		writeError(w, http.StatusNotFound, "结算单不存在")
		return
	}
	var collections []CollectionRecord
	for _, c := range a.data.CollectionRecords {
		if c.SettlementID == id {
			collections = append(collections, c)
		}
	}
	sort.Slice(collections, func(i, j int) bool {
		return collections[i].CreatedAt.After(collections[j].CreatedAt)
	})
	var logs []AuditLog
	for _, l := range a.data.AuditLogs {
		if l.OrderID == set.OrderID {
			logs = append(logs, l)
		}
	}
	sort.Slice(logs, func(i, j int) bool {
		return logs[i].CreatedAt.After(logs[j].CreatedAt)
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"settlement":  set,
		"collections": collections,
		"auditLogs":   logs,
	})
}

func (a *App) handleCollections(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settlementID := r.URL.Query().Get("settlementId")
		a.mu.Lock()
		var records []CollectionRecord
		if settlementID != "" {
			for _, c := range a.data.CollectionRecords {
				if c.SettlementID == settlementID {
					records = append(records, c)
				}
			}
		} else {
			records = append([]CollectionRecord(nil), a.data.CollectionRecords...)
		}
		a.mu.Unlock()
		sort.Slice(records, func(i, j int) bool {
			return records[i].CreatedAt.After(records[j].CreatedAt)
		})
		writeJSON(w, http.StatusOK, records)
	case http.MethodPost:
		var req collectionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "请求体不是有效 JSON")
			return
		}
		settlementID := strings.TrimSpace(r.URL.Query().Get("settlementId"))
		a.createCollection(w, settlementID, req.Content, req.Operator)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *App) handleCollectionAction(w http.ResponseWriter, r *http.Request) {
	_ = strings.TrimPrefix(r.URL.Path, "/api/collections/")
	writeError(w, http.StatusNotFound, "not found")
}

func (a *App) handleCustomerTerm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	a.mu.Lock()
	termDays := 0
	if name != "" {
		for _, ct := range a.data.CustomerTerms {
			if ct.CustomerName == name {
				termDays = ct.PaymentTermDays
				break
			}
		}
	}
	a.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"customerName":    name,
		"paymentTermDays": termDays,
	})
}

func (a *App) findCustomerTermLocked(customerName string) int {
	for _, ct := range a.data.CustomerTerms {
		if ct.CustomerName == customerName {
			return ct.PaymentTermDays
		}
	}
	return 0
}

func (a *App) saveCustomerTermLocked(customerName string, termDays int) {
	for i := range a.data.CustomerTerms {
		if a.data.CustomerTerms[i].CustomerName == customerName {
			a.data.CustomerTerms[i].PaymentTermDays = termDays
			return
		}
	}
	a.data.CustomerTerms = append(a.data.CustomerTerms, CustomerTerm{
		CustomerName:    customerName,
		PaymentTermDays: termDays,
	})
}

func (a *App) createCollection(w http.ResponseWriter, settlementID, content, operator string) {
	a.mu.Lock()
	defer a.mu.Unlock()

	content = strings.TrimSpace(content)
	settlementID = strings.TrimSpace(settlementID)
	if settlementID == "" {
		writeError(w, http.StatusBadRequest, "缺少结算单ID")
		return
	}
	if content == "" {
		writeError(w, http.StatusBadRequest, "催收内容不能为空")
		return
	}
	var setIdx = -1
	for i := range a.data.Settlements {
		if a.data.Settlements[i].ID == settlementID {
			setIdx = i
			break
		}
	}
	if setIdx < 0 {
		writeError(w, http.StatusNotFound, "结算单不存在")
		return
	}
	now := time.Now()
	rec := CollectionRecord{
		ID:           newID("col"),
		SettlementID: settlementID,
		Content:      content,
		Operator:     strings.TrimSpace(operator),
		CreatedAt:    now,
	}
	if rec.Operator == "" {
		rec.Operator = "财务"
	}
	a.data.CollectionRecords = append(a.data.CollectionRecords, rec)

	set := &a.data.Settlements[setIdx]
	a.appendAuditLocked(set.OrderID, "collection",
		fmt.Sprintf("催收记录：%s（经办人：%s）", content, rec.Operator))

	if err := a.saveLocked(); err != nil {
		writeError(w, http.StatusInternalServerError, "保存催收记录失败")
		return
	}
	writeJSON(w, http.StatusCreated, rec)
}

func moneyStr(cent int) string {
	return fmt.Sprintf("¥%.2f", float64(cent)/100)
}

func (a *App) settleOrder(w http.ResponseWriter, orderID, remark string, dueDateStr string, paymentTermDays int) {
	a.mu.Lock()
	defer a.mu.Unlock()

	idx := a.findOrderIndex(orderID)
	if idx < 0 {
		writeError(w, http.StatusNotFound, "订单不存在")
		return
	}
	order := &a.data.Orders[idx]
	if order.Status != StatusDraft {
		writeError(w, http.StatusConflict, "只有待结算订单可以生成结算单")
		return
	}
	now := time.Now()
	var dueDate *time.Time
	originalTermDays := paymentTermDays
	termSource := ""

	if strings.TrimSpace(dueDateStr) != "" {
		if t, err := time.Parse("2006-01-02", strings.TrimSpace(dueDateStr)); err == nil {
			dueDate = &t
		} else if t, err := time.Parse(time.RFC3339, strings.TrimSpace(dueDateStr)); err == nil {
			dueDate = &t
		}
		termSource = "手动指定日期"
	}

	if dueDate == nil {
		if paymentTermDays <= 0 {
			paymentTermDays = a.findCustomerTermLocked(order.CustomerName)
		}
		if paymentTermDays > 0 {
			t := now.AddDate(0, 0, paymentTermDays)
			dueDate = &t
			if originalTermDays > 0 {
				termSource = "指定账期"
				a.saveCustomerTermLocked(order.CustomerName, paymentTermDays)
			} else if a.findCustomerTermLocked(order.CustomerName) > 0 {
				termSource = "客户账期"
			} else {
				termSource = "默认30天"
				a.saveCustomerTermLocked(order.CustomerName, paymentTermDays)
			}
		}
	}

	if dueDate == nil {
		t := now.AddDate(0, 0, 30)
		dueDate = &t
		paymentTermDays = 30
		termSource = "默认30天"
		a.saveCustomerTermLocked(order.CustomerName, paymentTermDays)
	}
	settlement := Settlement{
		ID:             newID("set"),
		SettlementNo:   nextBizNo("SET"),
		OrderID:        order.ID,
		OrderNo:        order.OrderNo,
		CustomerName:   order.CustomerName,
		ReceivableFee:  order.TotalFee,
		PaidFee:        0,
		OutstandingFee: order.TotalFee,
		DueDate:        dueDate,
		Overdue:        false,
		OverdueDays:    0,
		Status:         "unpaid",
		CreatedAt:      now,
		Remark:         strings.TrimSpace(remark),
	}
	order.Status = StatusSettled
	order.SettlementID = settlement.ID
	order.SettledAt = &now
	order.SettlementRemark = settlement.Remark
	a.data.Settlements = append(a.data.Settlements, settlement)
	var settleMsg string
	if termSource == "手动指定日期" {
		settleMsg = fmt.Sprintf("生成结算单 %s，到期日 %s（手动指定）",
			settlement.SettlementNo, dueDate.Format("2006-01-02"))
	} else {
		settleMsg = fmt.Sprintf("生成结算单 %s，账期 %d 天（%s），到期日 %s",
			settlement.SettlementNo, paymentTermDays, termSource, dueDate.Format("2006-01-02"))
	}
	a.appendAuditLocked(order.ID, "settle", settleMsg)

	if err := a.saveLocked(); err != nil {
		writeError(w, http.StatusInternalServerError, "保存结算单失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"order":           order,
		"settlement":      settlement,
		"paymentTermDays": paymentTermDays,
		"termSource":      termSource,
	})
}

func (a *App) payOrder(w http.ResponseWriter, orderID, paymentMethod string, paidAmount int) {
	a.mu.Lock()
	defer a.mu.Unlock()

	idx := a.findOrderIndex(orderID)
	if idx < 0 {
		writeError(w, http.StatusNotFound, "订单不存在")
		return
	}
	order := &a.data.Orders[idx]
	if order.Status != StatusSettled {
		writeError(w, http.StatusConflict, "只有已出结算单的订单可以确认收款")
		return
	}
	paymentMethod = strings.TrimSpace(paymentMethod)
	if paymentMethod == "" {
		writeError(w, http.StatusBadRequest, "请选择收款方式")
		return
	}
	if paidAmount <= 0 {
		paidAmount = order.TotalFee
	}

	now := time.Now()
	var setIdx = -1
	for i := range a.data.Settlements {
		if a.data.Settlements[i].ID == order.SettlementID {
			setIdx = i
			break
		}
	}
	if setIdx < 0 {
		writeError(w, http.StatusNotFound, "关联结算单不存在")
		return
	}
	s := &a.data.Settlements[setIdx]
	newPaidFee := s.PaidFee + paidAmount
	if newPaidFee > s.ReceivableFee {
		writeError(w, http.StatusBadRequest, "实收金额不能超过应收金额")
		return
	}
	wasOverdue := s.Overdue
	overdueDaysRecorded := 0
	if wasOverdue {
		if s.OverdueAt != nil {
			overdueDaysRecorded = int(now.Sub(*s.OverdueAt).Hours()/24) + 1
		} else if s.DueDate != nil {
			overdueDaysRecorded = int(now.Sub(*s.DueDate).Hours()/24) + 1
		}
		if overdueDaysRecorded > s.OverdueDays {
			s.OverdueDays = overdueDaysRecorded
		}
	}
	s.PaidFee = newPaidFee
	s.OutstandingFee = s.ReceivableFee - newPaidFee
	if s.OutstandingFee == 0 {
		s.Status = "paid"
		s.PaidAt = &now
		s.PaymentMethod = paymentMethod
		if wasOverdue {
			s.Overdue = false
			a.appendAuditLocked(order.ID, "overdue_clear",
				fmt.Sprintf("结算单 %s 已全额收款，逾期标记解除，累计逾期 %d 天",
					s.SettlementNo, s.OverdueDays))
		}
		order.Status = StatusPaid
		order.PaidAt = &now
		order.PaymentMethod = paymentMethod
		a.appendAuditLocked(order.ID, "pay",
			fmt.Sprintf("全额收款 %s：%s", moneyStr(paidAmount), paymentMethod))
	} else {
		s.PaymentMethod = paymentMethod
		order.PaymentMethod = paymentMethod
		if wasOverdue && s.OutstandingFee > 0 {
			a.appendAuditLocked(order.ID, "partial_pay",
				fmt.Sprintf("部分收款 %s，尚欠 %s（仍逾期）",
					moneyStr(paidAmount), moneyStr(s.OutstandingFee)))
		} else if wasOverdue && s.OutstandingFee == 0 {
		} else {
			a.appendAuditLocked(order.ID, "partial_pay",
				fmt.Sprintf("部分收款 %s：%s，尚欠 %s",
					moneyStr(paidAmount), paymentMethod, moneyStr(s.OutstandingFee)))
		}
	}

	if err := a.saveLocked(); err != nil {
		writeError(w, http.StatusInternalServerError, "保存收款状态失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"order":          order,
		"settlement":     s,
		"overdueCleared": wasOverdue && s.OutstandingFee == 0,
		"overdueDays":    s.OverdueDays,
	})
}

func (a *App) cancelOrder(w http.ResponseWriter, orderID string) {
	a.mu.Lock()
	defer a.mu.Unlock()

	idx := a.findOrderIndex(orderID)
	if idx < 0 {
		writeError(w, http.StatusNotFound, "订单不存在")
		return
	}
	order := &a.data.Orders[idx]
	if order.Status == StatusPaid {
		writeError(w, http.StatusConflict, "已收款订单不能取消")
		return
	}
	if order.Status == StatusCancelled {
		writeError(w, http.StatusConflict, "订单已取消")
		return
	}
	now := time.Now()
	order.Status = StatusCancelled
	order.CancelledAt = &now
	a.appendAuditLocked(order.ID, "cancel", "取消订单")

	if err := a.saveLocked(); err != nil {
		writeError(w, http.StatusInternalServerError, "保存取消状态失败")
		return
	}
	writeJSON(w, http.StatusOK, order)
}

func (a *App) handleSettlements(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	a.mu.Lock()
	settlements := append([]Settlement(nil), a.data.Settlements...)
	a.mu.Unlock()
	sort.Slice(settlements, func(i, j int) bool {
		return settlements[i].CreatedAt.After(settlements[j].CreatedAt)
	})
	writeJSON(w, http.StatusOK, settlements)
}

func (a *App) handleAuditLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	a.mu.Lock()
	logs := append([]AuditLog(nil), a.data.AuditLogs...)
	a.mu.Unlock()
	sort.Slice(logs, func(i, j int) bool {
		return logs[i].CreatedAt.After(logs[j].CreatedAt)
	})
	writeJSON(w, http.StatusOK, logs)
}

func buildOrder(req createOrderRequest) (Order, error) {
	req.CustomerName = strings.TrimSpace(req.CustomerName)
	req.Origin = strings.TrimSpace(req.Origin)
	req.Destination = strings.TrimSpace(req.Destination)
	req.VehicleType = strings.TrimSpace(req.VehicleType)
	if req.CustomerName == "" || req.Origin == "" || req.Destination == "" {
		return Order{}, errors.New("客户、起点和终点都不能为空")
	}
	if req.VehicleType == "" {
		req.VehicleType = "van"
	}
	if req.DistanceKM <= 0 {
		return Order{}, errors.New("配送公里数必须大于 0")
	}
	if req.WeightKG <= 0 {
		return Order{}, errors.New("货物重量必须大于 0")
	}
	order := Order{
		ID:           newID("ord"),
		OrderNo:      nextBizNo("ORD"),
		CustomerName: req.CustomerName,
		Origin:       req.Origin,
		Destination:  req.Destination,
		VehicleType:  req.VehicleType,
		DistanceKM:   req.DistanceKM,
		WeightKG:     req.WeightKG,
		Urgent:       req.Urgent,
		Remark:       strings.TrimSpace(req.Remark),
		Status:       StatusDraft,
		CreatedAt:    time.Now(),
	}
	applyPricing(&order)
	return order, nil
}

func applyPricing(order *Order) {
	baseFeeByVehicle := map[string]int{
		"bike":  1500,
		"van":   2800,
		"truck": 4600,
	}
	base, ok := baseFeeByVehicle[order.VehicleType]
	if !ok {
		base = baseFeeByVehicle["van"]
		order.VehicleType = "van"
	}
	order.BaseFee = base
	order.DistanceFee = int(math.Round(order.DistanceKM * 420))
	overWeight := math.Max(0, order.WeightKG-100)
	order.WeightFee = int(math.Round(overWeight * 8))
	if order.Urgent {
		order.UrgentFee = int(math.Round(float64(order.BaseFee+order.DistanceFee+order.WeightFee) * 0.18))
	}
	order.TotalFee = order.BaseFee + order.DistanceFee + order.WeightFee + order.UrgentFee
}

func (a *App) findOrderIndex(id string) int {
	for i := range a.data.Orders {
		if a.data.Orders[i].ID == id {
			return i
		}
	}
	return -1
}

func (a *App) appendAuditLocked(orderID, action, message string) {
	a.data.AuditLogs = append(a.data.AuditLogs, AuditLog{
		ID:        newID("log"),
		OrderID:   orderID,
		Action:    action,
		Message:   message,
		CreatedAt: time.Now(),
	})
}

func (a *App) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(a.dataFile), 0755); err != nil {
		return err
	}
	content, err := json.MarshalIndent(a.data, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(a.dataFile, content, 0644)
}

func nextBizNo(prefix string) string {
	return fmt.Sprintf("%s-%s-%04d", prefix, time.Now().Format("20060102-150405"), time.Now().Nanosecond()%10000)
}

func newID(prefix string) string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return prefix + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
