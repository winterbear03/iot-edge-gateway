package storage

import (
	"database/sql"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

type Outbox struct {
	db *sql.DB
}

type Pending struct {
	ID      int64
	Topic   string
	Dual    bool
	Payload []byte
}

func OpenOutbox(path string) (*Outbox, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// 单连接串行执行短 SQL，网络发送期间不占用数据库连接。
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA journal_mode=WAL;
		PRAGMA synchronous=FULL;
		CREATE TABLE IF NOT EXISTS mqtt_outbox (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			topic TEXT NOT NULL,
			dual INTEGER NOT NULL,
			payload BLOB NOT NULL
		)`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Outbox{db: db}, nil
}

func (o *Outbox) Put(topic string, dual bool, payload []byte) error {
	_, err := o.db.Exec("INSERT INTO mqtt_outbox(topic, dual, payload) VALUES (?, ?, ?)", topic, dual, payload)
	return err
}

func (o *Outbox) First() (Pending, error) {
	var p Pending
	err := o.db.QueryRow("SELECT id, topic, dual, payload FROM mqtt_outbox ORDER BY id LIMIT 1").
		Scan(&p.ID, &p.Topic, &p.Dual, &p.Payload)
	return p, err
}

func (o *Outbox) Ack(id int64) error {
	_, err := o.db.Exec("DELETE FROM mqtt_outbox WHERE id = ?", id)
	return err
}

func (o *Outbox) Close() error { return o.db.Close() }
