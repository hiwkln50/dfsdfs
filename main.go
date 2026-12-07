package main

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Product struct {
	ID        int     `json:"id"`
	SKU       string  `json:"sku"`
	Name      string  `json:"name"`
	Category  string  `json:"category"`
	CostPrice float64 `json:"cost_price"`
	Price     float64 `json:"price"`
	Stock     int     `json:"stock"`
}

type Order struct {
	ID          int     `json:"id"`
	Customer    string  `json:"customer"`
	ProductID   int     `json:"product_id"`
	SKU         string  `json:"sku"`
	ProductName string  `json:"product_name"`
	Quantity    int     `json:"quantity"`
	UnitPrice   float64 `json:"unit_price"`
	CostPrice   float64 `json:"cost_price"`
	Total       float64 `json:"total"`
	Status      string  `json:"status"`
	CreatedAt   string  `json:"created_at"`
}

type StockMovement struct {
	ID          int    `json:"id"`
	ProductID   int    `json:"product_id"`
	SKU         string `json:"sku"`
	ProductName string `json:"product_name"`
	ActionType  string `json:"action_type"`
	Delta       int    `json:"delta"`
	StockAfter  int    `json:"stock_after"`
	Note        string `json:"note"`
	CreatedAt   string `json:"created_at"`
}

var db *sql.DB

func logMovement(execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}, productID int, actionType string, delta int, stockAfter int, note string, createdAt string) error {
	_, err := execer.Exec(`
		INSERT INTO stock_movements (product_id, action_type, delta, stock_after, note, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, productID, actionType, delta, stockAfter, note, createdAt)
	return err
}

func ensureColumn(table, col, def string) {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			if strings.EqualFold(name, col) {
				return
			}
		}
	}
	_, _ = db.Exec("ALTER TABLE " + table + " ADD COLUMN " + col + " " + def)
}

func initDB() {
	var err error
	db, err = sql.Open("sqlite", "file:orders.db?_pragma=busy_timeout(5000)")
	if err != nil {
		log.Fatal("Ошибка открытия БД:", err)
	}

	schema := `
	CREATE TABLE IF NOT EXISTS products (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		sku TEXT NOT NULL UNIQUE,
		name TEXT NOT NULL UNIQUE,
		category TEXT NOT NULL DEFAULT 'Общее',
		cost_price REAL NOT NULL DEFAULT 0 CHECK(cost_price >= 0),
		price REAL NOT NULL CHECK(price >= 0),
		stock INTEGER NOT NULL CHECK(stock >= 0)
	);

	CREATE TABLE IF NOT EXISTS orders (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		customer TEXT NOT NULL,
		product_id INTEGER NOT NULL,
		quantity INTEGER NOT NULL CHECK(quantity > 0),
		total REAL NOT NULL CHECK(total >= 0),
		status TEXT NOT NULL DEFAULT 'new',
		created_at TEXT NOT NULL,
		FOREIGN KEY(product_id) REFERENCES products(id)
	);

	CREATE TABLE IF NOT EXISTS stock_movements (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		product_id INTEGER NOT NULL,
		action_type TEXT NOT NULL,
		delta INTEGER NOT NULL,
		stock_after INTEGER NOT NULL,
		note TEXT NOT NULL,
		created_at TEXT NOT NULL,
		FOREIGN KEY(product_id) REFERENCES products(id)
	);
	`
	if _, err := db.Exec(schema); err != nil {
		log.Fatal("Ошибка создания таблиц:", err)
	}

	ensureColumn("products", "sku", "TEXT NOT NULL DEFAULT ''")
	ensureColumn("products", "category", "TEXT NOT NULL DEFAULT 'Общее'")
	ensureColumn("products", "cost_price", "REAL NOT NULL DEFAULT 0")

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM products").Scan(&count); err == nil && count == 0 {
		now := time.Now().Format("2006-01-02 15:04")
		seed := []Product{
			{SKU: "SKU-101", Name: "Кофе зерновой Бразилия 1кг", Category: "Бакалея", CostPrice: 890, Price: 1450, Stock: 18},
			{SKU: "SKU-102", Name: "Сироп ванильный 1л", Category: "Ингредиенты", CostPrice: 280, Price: 520, Stock: 12},
			{SKU: "SKU-103", Name: "Стаканы бумажные 300мл (100 шт)", Category: "Упаковка", CostPrice: 210, Price: 390, Stock: 4},
			{SKU: "SKU-104", Name: "Крышки купольные (100 шт)", Category: "Упаковка", CostPrice: 160, Price: 310, Stock: 0},
		}
		for _, p := range seed {
			res, err := db.Exec(`
				INSERT INTO products (sku, name, category, cost_price, price, stock)
				VALUES (?, ?, ?, ?, ?, ?)
			`, p.SKU, p.Name, p.Category, p.CostPrice, p.Price, p.Stock)
			if err == nil {
				pid, _ := res.LastInsertId()
				_ = logMovement(db, int(pid), "init", p.Stock, p.Stock, "Стартовый остаток на складе", now)
			}
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func escapeXML(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return r.Replace(s)
}

func handleProducts(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := db.Query(`
			SELECT id, sku, name, category, cost_price, price, stock
			FROM products
			ORDER BY id DESC
		`)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка чтения товаров")
			return
		}
		defer rows.Close()

		list := make([]Product, 0)
		for rows.Next() {
			var p Product
			if err := rows.Scan(&p.ID, &p.SKU, &p.Name, &p.Category, &p.CostPrice, &p.Price, &p.Stock); err == nil {
				list = append(list, p)
			}
		}
		writeJSON(w, http.StatusOK, list)

	case http.MethodPost:
		var req struct {
			SKU       string  `json:"sku"`
			Name      string  `json:"name"`
			Category  string  `json:"category"`
			CostPrice float64 `json:"cost_price"`
			Price     float64 `json:"price"`
			Stock     int     `json:"stock"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "Некорректный JSON")
			return
		}
		req.Name = strings.TrimSpace(req.Name)
		req.SKU = strings.TrimSpace(req.SKU)
		req.Category = strings.TrimSpace(req.Category)
		if req.Category == "" {
			req.Category = "Общее"
		}
		if req.Name == "" || req.Price <= 0 || req.CostPrice < 0 || req.Stock < 0 {
			writeError(w, http.StatusBadRequest, "Проверьте название, цену продажи (> 0), себестоимость (>= 0) и остаток (>= 0)")
			return
		}

		tx, err := db.Begin()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка старта транзакции")
			return
		}
		defer tx.Rollback()

		if req.SKU == "" {
			var maxID int
			_ = tx.QueryRow("SELECT COALESCE(MAX(id), 0) + 1 FROM products").Scan(&maxID)
			req.SKU = fmt.Sprintf("SKU-%03d", maxID+100)
		}

		res, err := tx.Exec(`
			INSERT INTO products (sku, name, category, cost_price, price, stock)
			VALUES (?, ?, ?, ?, ?, ?)
		`, req.SKU, req.Name, req.Category, req.CostPrice, req.Price, req.Stock)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Не удалось добавить товар (возможно, дублируется артикул или название)")
			return
		}
		id, _ := res.LastInsertId()
		now := time.Now().Format("2006-01-02 15:04")

		if err := logMovement(tx, int(id), "init", req.Stock, req.Stock, "Приёмка нового товара ("+req.SKU+")", now); err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка записи истории")
			return
		}

		if err := tx.Commit(); err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка фиксации транзакции")
			return
		}

		writeJSON(w, http.StatusCreated, Product{
			ID:        int(id),
			SKU:       req.SKU,
			Name:      req.Name,
			Category:  req.Category,
			CostPrice: req.CostPrice,
			Price:     req.Price,
			Stock:     req.Stock,
		})

	default:
		writeError(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
	}
}

func handleProductRestock(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "Некорректный ID товара")
		return
	}

	var req struct {
		Amount int    `json:"amount"`
		Note   string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Некорректный JSON")
		return
	}
	if req.Amount <= 0 {
		writeError(w, http.StatusBadRequest, "Количество пополнения должно быть больше 0")
		return
	}

	tx, err := db.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка старта транзакции")
		return
	}
	defer tx.Rollback()

	var currentStock int
	var name, sku string
	err = tx.QueryRow("SELECT sku, name, stock FROM products WHERE id = ?", id).Scan(&sku, &name, &currentStock)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "Товар не найден")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка чтения товара")
		return
	}

	newStock := currentStock + req.Amount
	if _, err := tx.Exec("UPDATE products SET stock = ? WHERE id = ?", newStock, id); err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка обновления остатка")
		return
	}

	now := time.Now().Format("2006-01-02 15:04")
	note := strings.TrimSpace(req.Note)
	if note == "" {
		note = fmt.Sprintf("Приёмка +%d шт. (%s: %d -> %d)", req.Amount, sku, currentStock, newStock)
	}
	if err := logMovement(tx, id, "restock", req.Amount, newStock, note, now); err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка записи истории")
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка фиксации транзакции")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":    id,
		"sku":   sku,
		"name":  name,
		"stock": newStock,
	})
}

func handleProductWriteoff(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "Некорректный ID товара")
		return
	}

	var req struct {
		Amount int    `json:"amount"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Некорректный JSON")
		return
	}
	if req.Amount <= 0 {
		writeError(w, http.StatusBadRequest, "Количество списания должно быть больше 0")
		return
	}

	tx, err := db.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка старта транзакции")
		return
	}
	defer tx.Rollback()

	var currentStock int
	var name, sku string
	err = tx.QueryRow("SELECT sku, name, stock FROM products WHERE id = ?", id).Scan(&sku, &name, &currentStock)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "Товар не найден")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка чтения товара")
		return
	}

	if currentStock < req.Amount {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Нельзя списать %d шт. — на складе всего %d шт.", req.Amount, currentStock))
		return
	}

	newStock := currentStock - req.Amount
	if _, err := tx.Exec("UPDATE products SET stock = ? WHERE id = ?", newStock, id); err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка списания товара")
		return
	}

	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "Брак / инвентаризация"
	}
	now := time.Now().Format("2006-01-02 15:04")
	note := fmt.Sprintf("Списание -%d шт. (%s: %s)", req.Amount, sku, reason)
	if err := logMovement(tx, id, "writeoff", -req.Amount, newStock, note, now); err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка записи истории")
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка фиксации транзакции")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":    id,
		"sku":   sku,
		"name":  name,
		"stock": newStock,
	})
}

func handleOrders(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := db.Query(`
			SELECT o.id, o.customer, o.product_id, p.sku, p.name, o.quantity, p.price, p.cost_price, o.total, o.status, o.created_at
			FROM orders o
			JOIN products p ON p.id = o.product_id
			ORDER BY o.id DESC
		`)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка чтения заказов")
			return
		}
		defer rows.Close()

		list := make([]Order, 0)
		for rows.Next() {
			var o Order
			if err := rows.Scan(&o.ID, &o.Customer, &o.ProductID, &o.SKU, &o.ProductName, &o.Quantity, &o.UnitPrice, &o.CostPrice, &o.Total, &o.Status, &o.CreatedAt); err == nil {
				list = append(list, o)
			}
		}
		writeJSON(w, http.StatusOK, list)

	case http.MethodPost:
		var req struct {
			Customer  string `json:"customer"`
			ProductID int    `json:"product_id"`
			Quantity  int    `json:"quantity"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "Некорректный JSON")
			return
		}
		req.Customer = strings.TrimSpace(req.Customer)
		if req.Customer == "" || req.ProductID <= 0 || req.Quantity <= 0 {
			writeError(w, http.StatusBadRequest, "Укажите клиента, товар и количество (> 0)")
			return
		}

		tx, err := db.Begin()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка старта транзакции")
			return
		}
		defer tx.Rollback()

		var name, sku string
		var price, costPrice float64
		var stock int
		err = tx.QueryRow("SELECT sku, name, price, cost_price, stock FROM products WHERE id = ?", req.ProductID).
			Scan(&sku, &name, &price, &costPrice, &stock)
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "Товар не найден")
			return
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка чтения товара")
			return
		}

		if stock == 0 {
			writeError(w, http.StatusBadRequest, "Товар закончился (остаток: 0). Пополните склад перед отгрузкой")
			return
		}
		if stock < req.Quantity {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("Недостаточно товара (доступно: %d шт.)", stock))
			return
		}

		newStock := stock - req.Quantity
		if _, err := tx.Exec("UPDATE products SET stock = ? WHERE id = ?", newStock, req.ProductID); err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка списания остатков")
			return
		}

		total := price * float64(req.Quantity)
		now := time.Now().Format("2006-01-02 15:04")
		res, err := tx.Exec(
			"INSERT INTO orders (customer, product_id, quantity, total, status, created_at) VALUES (?, ?, ?, ?, 'new', ?)",
			req.Customer, req.ProductID, req.Quantity, total, now,
		)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка создания заказа")
			return
		}

		orderID, _ := res.LastInsertId()
		note := fmt.Sprintf("Резерв под заказ #%d (%s)", orderID, req.Customer)
		if err := logMovement(tx, req.ProductID, "sale", -req.Quantity, newStock, note, now); err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка записи истории")
			return
		}

		if err := tx.Commit(); err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка фиксации транзакции")
			return
		}

		writeJSON(w, http.StatusCreated, Order{
			ID:          int(orderID),
			Customer:    req.Customer,
			ProductID:   req.ProductID,
			SKU:         sku,
			ProductName: name,
			Quantity:    req.Quantity,
			UnitPrice:   price,
			CostPrice:   costPrice,
			Total:       total,
			Status:      "new",
			CreatedAt:   now,
		})

	default:
		writeError(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
	}
}

func handleOrderStatus(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "Некорректный ID заказа")
		return
	}

	var req struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Некорректный JSON")
		return
	}

	valid := map[string]bool{
		"new":      true,
		"picking":  true,
		"shipped":  true,
		"done":     true,
		"canceled": true,
	}
	if !valid[req.Status] {
		writeError(w, http.StatusBadRequest, "Недопустимый статус заказа")
		return
	}

	tx, err := db.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка старта транзакции")
		return
	}
	defer tx.Rollback()

	var currentStatus string
	var productID, qty int
	err = tx.QueryRow("SELECT status, product_id, quantity FROM orders WHERE id = ?", id).Scan(&currentStatus, &productID, &qty)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "Заказ не найден")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка чтения заказа")
		return
	}

	now := time.Now().Format("2006-01-02 15:04")

	if currentStatus != "canceled" && req.Status == "canceled" {
		if _, err := tx.Exec("UPDATE products SET stock = stock + ? WHERE id = ?", qty, productID); err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка возврата остатков")
			return
		}
		var stockAfter int
		if err := tx.QueryRow("SELECT stock FROM products WHERE id = ?", productID).Scan(&stockAfter); err == nil {
			_ = logMovement(tx, productID, "cancel_return", qty, stockAfter, fmt.Sprintf("Отмена заказа #%d — возврат на склад", id), now)
		}
	}

	if _, err := tx.Exec("UPDATE orders SET status = ? WHERE id = ?", req.Status, id); err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка обновления статуса")
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка фиксации транзакции")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": req.Status})
}

func handleOrderDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "Некорректный ID заказа")
		return
	}

	tx, err := db.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка старта транзакции")
		return
	}
	defer tx.Rollback()

	var status, customer string
	var productID, qty int
	err = tx.QueryRow("SELECT status, customer, product_id, quantity FROM orders WHERE id = ?", id).Scan(&status, &customer, &productID, &qty)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "Заказ не найден")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка чтения заказа")
		return
	}

	if status != "canceled" {
		if _, err := tx.Exec("UPDATE products SET stock = stock + ? WHERE id = ?", qty, productID); err != nil {
			writeError(w, http.StatusInternalServerError, "Ошибка возврата остатков")
			return
		}
		var stockAfter int
		if err := tx.QueryRow("SELECT stock FROM products WHERE id = ?", productID).Scan(&stockAfter); err == nil {
			now := time.Now().Format("2006-01-02 15:04")
			_ = logMovement(tx, productID, "cancel_return", qty, stockAfter, fmt.Sprintf("Удаление заказа #%d (%s)", id, customer), now)
		}
	}

	if _, err := tx.Exec("DELETE FROM orders WHERE id = ?", id); err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка удаления заказа")
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка фиксации транзакции")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func handleMovements(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Разрешён только GET")
		return
	}

	productIDParam := strings.TrimSpace(r.URL.Query().Get("product_id"))
	var rows *sql.Rows
	var err error

	if productIDParam != "" {
		pid, convErr := strconv.Atoi(productIDParam)
		if convErr != nil || pid <= 0 {
			writeError(w, http.StatusBadRequest, "Некорректный product_id")
			return
		}
		rows, err = db.Query(`
			SELECT m.id, m.product_id, p.sku, p.name, m.action_type, m.delta, m.stock_after, m.note, m.created_at
			FROM stock_movements m
			JOIN products p ON p.id = m.product_id
			WHERE m.product_id = ?
			ORDER BY m.id DESC
			LIMIT 150
		`, pid)
	} else {
		rows, err = db.Query(`
			SELECT m.id, m.product_id, p.sku, p.name, m.action_type, m.delta, m.stock_after, m.note, m.created_at
			FROM stock_movements m
			JOIN products p ON p.id = m.product_id
			ORDER BY m.id DESC
			LIMIT 150
		`)
	}

	if err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка чтения истории")
		return
	}
	defer rows.Close()

	list := make([]StockMovement, 0)
	for rows.Next() {
		var m StockMovement
		if err := rows.Scan(&m.ID, &m.ProductID, &m.SKU, &m.ProductName, &m.ActionType, &m.Delta, &m.StockAfter, &m.Note, &m.CreatedAt); err == nil {
			list = append(list, m)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

func handleExportOrdersCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Разрешён только GET")
		return
	}

	rows, err := db.Query(`
		SELECT o.id, o.customer, p.sku, p.name, o.quantity, p.price, o.total, o.status, o.created_at
		FROM orders o
		JOIN products p ON p.id = o.product_id
		ORDER BY o.id DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка формирования отчёта")
		return
	}
	defer rows.Close()

	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	cw := csv.NewWriter(&buf)
	cw.Comma = ';'

	_ = cw.Write([]string{"ID заказа", "Клиент", "Артикул", "Товар", "Количество", "Цена за ед.", "Сумма", "Статус", "Дата создания"})
	for rows.Next() {
		var id, qty int
		var customer, sku, name, status, createdAt string
		var price, total float64
		if err := rows.Scan(&id, &customer, &sku, &name, &qty, &price, &total, &status, &createdAt); err == nil {
			_ = cw.Write([]string{
				strconv.Itoa(id),
				customer,
				sku,
				name,
				strconv.Itoa(qty),
				fmt.Sprintf("%.2f", price),
				fmt.Sprintf("%.2f", total),
				status,
				createdAt,
			})
		}
	}
	cw.Flush()

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="orders_report.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func handleExportProductsCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Разрешён только GET")
		return
	}

	rows, err := db.Query(`
		SELECT id, sku, name, category, cost_price, price, stock
		FROM products
		ORDER BY id DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка формирования отчёта по складу")
		return
	}
	defer rows.Close()

	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	cw := csv.NewWriter(&buf)
	cw.Comma = ';'

	_ = cw.Write([]string{"ID", "Артикул", "Товар", "Категория", "Себестоимость", "Цена продажи", "Остаток", "Стоимость склада", "Маржа с ед."})
	for rows.Next() {
		var id, stock int
		var sku, name, category string
		var cost, price float64
		if err := rows.Scan(&id, &sku, &name, &category, &cost, &price, &stock); err == nil {
			stockSum := price * float64(stock)
			marginUnit := price - cost
			_ = cw.Write([]string{
				strconv.Itoa(id),
				sku,
				name,
				category,
				fmt.Sprintf("%.2f", cost),
				fmt.Sprintf("%.2f", price),
				strconv.Itoa(stock),
				fmt.Sprintf("%.2f", stockSum),
				fmt.Sprintf("%.2f", marginUnit),
			})
		}
	}
	cw.Flush()

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="products_stock.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func handleExportMovementsCSV(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Разрешён только GET")
		return
	}

	rows, err := db.Query(`
		SELECT m.id, m.created_at, p.sku, p.name, m.action_type, m.delta, m.stock_after, m.note
		FROM stock_movements m
		JOIN products p ON p.id = m.product_id
		ORDER BY m.id DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Ошибка формирования отчёта по движениям")
		return
	}
	defer rows.Close()

	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	cw := csv.NewWriter(&buf)
	cw.Comma = ';'

	_ = cw.Write([]string{"ID записи", "Дата и время", "Артикул", "Товар", "Тип операции", "Изменение", "Остаток после", "Примечание"})
	for rows.Next() {
		var id, delta, after int
		var createdAt, sku, name, action, note string
		if err := rows.Scan(&id, &createdAt, &sku, &name, &action, &delta, &after, &note); err == nil {
			_ = cw.Write([]string{
				strconv.Itoa(id),
				createdAt,
				sku,
				name,
				action,
				strconv.Itoa(delta),
				strconv.Itoa(after),
				note,
			})
		}
	}
	cw.Flush()

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="stock_movements.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func handleExportFullExcel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Разрешён только GET")
		return
	}

	var out bytes.Buffer
	out.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	out.WriteString(`<?mso-application progid="Excel.Sheet"?>` + "\n")
	out.WriteString(`<Workbook xmlns="urn:schemas-microsoft-com:office:spreadsheet" xmlns:ss="urn:schemas-microsoft-com:office:spreadsheet">` + "\n")
	out.WriteString(`<Styles>
  <Style ss:ID="Default" ss:Name="Normal">
    <Alignment ss:Vertical="Center" ss:WrapText="1"/>
    <Font ss:FontName="Calibri" ss:Size="11" ss:Color="#0F172A"/>
  </Style>
  <Style ss:ID="Header">
    <Alignment ss:Horizontal="Center" ss:Vertical="Center" ss:WrapText="1"/>
    <Borders>
      <Border ss:Position="Bottom" ss:LineStyle="Continuous" ss:Weight="2" ss:Color="#1E3A8A"/>
      <Border ss:Position="Top" ss:LineStyle="Continuous" ss:Weight="1" ss:Color="#1E3A8A"/>
      <Border ss:Position="Left" ss:LineStyle="Continuous" ss:Weight="1" ss:Color="#1E3A8A"/>
      <Border ss:Position="Right" ss:LineStyle="Continuous" ss:Weight="1" ss:Color="#1E3A8A"/>
    </Borders>
    <Font ss:FontName="Calibri" ss:Size="11" ss:Bold="1" ss:Color="#FFFFFF"/>
    <Interior ss:Color="#1D4ED8" ss:Pattern="Solid"/>
  </Style>
  <Style ss:ID="TextCell">
    <Alignment ss:Vertical="Center" ss:WrapText="1"/>
    <Borders>
      <Border ss:Position="Bottom" ss:LineStyle="Continuous" ss:Weight="1" ss:Color="#E2E8F0"/>
      <Border ss:Position="Left" ss:LineStyle="Continuous" ss:Weight="1" ss:Color="#E2E8F0"/>
      <Border ss:Position="Right" ss:LineStyle="Continuous" ss:Weight="1" ss:Color="#E2E8F0"/>
    </Borders>
  </Style>
  <Style ss:ID="IntCell">
    <Alignment ss:Horizontal="Right" ss:Vertical="Center"/>
    <Borders>
      <Border ss:Position="Bottom" ss:LineStyle="Continuous" ss:Weight="1" ss:Color="#E2E8F0"/>
      <Border ss:Position="Left" ss:LineStyle="Continuous" ss:Weight="1" ss:Color="#E2E8F0"/>
      <Border ss:Position="Right" ss:LineStyle="Continuous" ss:Weight="1" ss:Color="#E2E8F0"/>
    </Borders>
    <NumberFormat ss:Format="#,##0"/>
  </Style>
  <Style ss:ID="MoneyCell">
    <Alignment ss:Horizontal="Right" ss:Vertical="Center"/>
    <Borders>
      <Border ss:Position="Bottom" ss:LineStyle="Continuous" ss:Weight="1" ss:Color="#E2E8F0"/>
      <Border ss:Position="Left" ss:LineStyle="Continuous" ss:Weight="1" ss:Color="#E2E8F0"/>
      <Border ss:Position="Right" ss:LineStyle="Continuous" ss:Weight="1" ss:Color="#E2E8F0"/>
    </Borders>
    <NumberFormat ss:Format="#,##0.00"/>
  </Style>
</Styles>
`)

	writeCell := func(val string, styleID string, isNum bool) {
		if isNum {
			out.WriteString(`<Cell ss:StyleID="` + styleID + `"><Data ss:Type="Number">` + escapeXML(val) + `</Data></Cell>`)
		} else {
			out.WriteString(`<Cell ss:StyleID="` + styleID + `"><Data ss:Type="String">` + escapeXML(val) + `</Data></Cell>`)
		}
	}

	// Лист 1: Заказы
	out.WriteString(`<Worksheet ss:Name="Заказы"><Table>`)
	for _, wCol := range []int{55, 115, 140, 95, 230, 75, 95, 105, 95} {
		out.WriteString(fmt.Sprintf(`<Column ss:AutoFitWidth="0" ss:Width="%d"/>`, wCol))
	}
	out.WriteString(`<Row ss:AutoFitHeight="0" ss:Height="26">`)
	for _, h := range []string{"ID", "Дата", "Клиент", "Артикул", "Товар", "Кол-во", "Цена", "Сумма", "Статус"} {
		writeCell(h, "Header", false)
	}
	out.WriteString("</Row>\n")
	if oRows, err := db.Query(`
		SELECT o.id, o.created_at, o.customer, p.sku, p.name, o.quantity, p.price, o.total, o.status
		FROM orders o JOIN products p ON p.id = o.product_id ORDER BY o.id DESC
	`); err == nil {
		defer oRows.Close()
		for oRows.Next() {
			var id, qty int
			var dt, cust, sku, pname, st string
			var price, tot float64
			if err := oRows.Scan(&id, &dt, &cust, &sku, &pname, &qty, &price, &tot, &st); err == nil {
				out.WriteString(`<Row ss:AutoFitHeight="0" ss:Height="20">`)
				writeCell(strconv.Itoa(id), "IntCell", true)
				writeCell(dt, "TextCell", false)
				writeCell(cust, "TextCell", false)
				writeCell(sku, "TextCell", false)
				writeCell(pname, "TextCell", false)
				writeCell(strconv.Itoa(qty), "IntCell", true)
				writeCell(fmt.Sprintf("%.2f", price), "MoneyCell", true)
				writeCell(fmt.Sprintf("%.2f", tot), "MoneyCell", true)
				writeCell(st, "TextCell", false)
				out.WriteString("</Row>\n")
			}
		}
	}
	out.WriteString("</Table></Worksheet>\n")

	// Лист 2: Склад и остатки
	out.WriteString(`<Worksheet ss:Name="Склад и остатки"><Table>`)
	for _, wCol := range []int{55, 95, 240, 120, 115, 115, 85, 135} {
		out.WriteString(fmt.Sprintf(`<Column ss:AutoFitWidth="0" ss:Width="%d"/>`, wCol))
	}
	out.WriteString(`<Row ss:AutoFitHeight="0" ss:Height="26">`)
	for _, h := range []string{"ID", "Артикул", "Товар", "Категория", "Себестоимость", "Цена продажи", "Остаток", "Стоимость остатков"} {
		writeCell(h, "Header", false)
	}
	out.WriteString("</Row>\n")
	if pRows, err := db.Query(`
		SELECT id, sku, name, category, cost_price, price, stock FROM products ORDER BY id DESC
	`); err == nil {
		defer pRows.Close()
		for pRows.Next() {
			var id, stock int
			var sku, name, cat string
			var cost, price float64
			if err := pRows.Scan(&id, &sku, &name, &cat, &cost, &price, &stock); err == nil {
				out.WriteString(`<Row ss:AutoFitHeight="0" ss:Height="20">`)
				writeCell(strconv.Itoa(id), "IntCell", true)
				writeCell(sku, "TextCell", false)
				writeCell(name, "TextCell", false)
				writeCell(cat, "TextCell", false)
				writeCell(fmt.Sprintf("%.2f", cost), "MoneyCell", true)
				writeCell(fmt.Sprintf("%.2f", price), "MoneyCell", true)
				writeCell(strconv.Itoa(stock), "IntCell", true)
				writeCell(fmt.Sprintf("%.2f", price*float64(stock)), "MoneyCell", true)
				out.WriteString("</Row>\n")
			}
		}
	}
	out.WriteString("</Table></Worksheet>\n")

	// Лист 3: Движения
	out.WriteString(`<Worksheet ss:Name="Движения"><Table>`)
	for _, wCol := range []int{60, 115, 95, 220, 120, 95, 105, 240} {
		out.WriteString(fmt.Sprintf(`<Column ss:AutoFitWidth="0" ss:Width="%d"/>`, wCol))
	}
	out.WriteString(`<Row ss:AutoFitHeight="0" ss:Height="26">`)
	for _, h := range []string{"ID", "Дата", "Артикул", "Товар", "Операция", "Изменение", "Остаток после", "Примечание"} {
		writeCell(h, "Header", false)
	}
	out.WriteString("</Row>\n")
	if mRows, err := db.Query(`
		SELECT m.id, m.created_at, p.sku, p.name, m.action_type, m.delta, m.stock_after, m.note
		FROM stock_movements m JOIN products p ON p.id = m.product_id ORDER BY m.id DESC
	`); err == nil {
		defer mRows.Close()
		for mRows.Next() {
			var id, delta, after int
			var dt, sku, name, act, note string
			if err := mRows.Scan(&id, &dt, &sku, &name, &act, &delta, &after, &note); err == nil {
				out.WriteString(`<Row ss:AutoFitHeight="0" ss:Height="20">`)
				writeCell(strconv.Itoa(id), "IntCell", true)
				writeCell(dt, "TextCell", false)
				writeCell(sku, "TextCell", false)
				writeCell(name, "TextCell", false)
				writeCell(act, "TextCell", false)
				writeCell(strconv.Itoa(delta), "IntCell", true)
				writeCell(strconv.Itoa(after), "IntCell", true)
				writeCell(note, "TextCell", false)
				out.WriteString("</Row>\n")
			}
		}
	}
	out.WriteString("</Table></Worksheet>\n")

	out.WriteString("</Workbook>\n")

	w.Header().Set("Content-Type", "application/vnd.ms-excel; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="wms_full_report.xls"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out.Bytes())
}

func main() {
	initDB()
	defer db.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/products", handleProducts)
	mux.HandleFunc("POST /api/products/{id}/restock", handleProductRestock)
	mux.HandleFunc("POST /api/products/{id}/writeoff", handleProductWriteoff)
	mux.HandleFunc("/api/orders", handleOrders)
	mux.HandleFunc("PATCH /api/orders/{id}/status", handleOrderStatus)
	mux.HandleFunc("DELETE /api/orders/{id}", handleOrderDelete)
	mux.HandleFunc("/api/movements", handleMovements)
	mux.HandleFunc("/api/export/orders.csv", handleExportOrdersCSV)
	mux.HandleFunc("/api/export/products.csv", handleExportProductsCSV)
	mux.HandleFunc("/api/export/movements.csv", handleExportMovementsCSV)
	mux.HandleFunc("/api/export/full.xls", handleExportFullExcel)
	mux.Handle("/", http.FileServer(http.Dir("./web")))

	addr := ":8080"
	fmt.Println("Сервер запущен: http://localhost" + addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}