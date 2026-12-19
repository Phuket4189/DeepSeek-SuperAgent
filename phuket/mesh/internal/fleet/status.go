package fleet

import (
	"database/sql"
	"errors"

	"google.golang.org/protobuf/proto"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

type Transmission struct {
	ID      string `json:"id"`
	Task    string `json:"task"`
	Kind    string `json:"kind"`
	Note    string `json:"note"`
	Created int64  `json:"created_ms"`
	Ack     int64  `json:"ack_ms"`
}
type Status struct {
	Version   string         `json:"version"`
	ID        string         `json:"device"`
	Label     string         `json:"label"`
	Core      string         `json:"core"`
	Workspace string         `json:"workspace"`
	Until     int64          `json:"expires_ms"`
	Seen      int64          `json:"last_sync_ms"`
	Online    bool           `json:"online"`
	Cursor    uint64         `json:"cursor"`
	Members   []*wire.Member `json:"members"`
	Transfers []Transmission `json:"transfers"`
	Tasks     []*wire.View   `json:"tasks"`
	Waiting   int            `json:"waiting"`
	Warning   string         `json:"warning,omitempty"`
}

const Version = "0.2.0-m2"

func (s *Store) Status() (Status, error) {
	me := s.Identity
	status := Status{Version: Version, ID: me.Card.ID, Label: me.Card.Label, Core: me.Membership.Core.ID,
		Workspace: me.Membership.Workspace, Until: me.Membership.Until,
		Transfers: []Transmission{}, Tasks: []*wire.View{}, Members: []*wire.Member{}}
	err := s.transact(func(tx *sql.Tx) error {
		r, lastSeen, err := last(tx)
		if err != nil {
			return err
		}
		now := s.now()
		status.Online = me.Allowed() && lastSeen != 0 && now >= lastSeen && now-lastSeen < OfflineAfter.Milliseconds()
		status.Cursor, status.Seen = r.Cursor, lastSeen
		for _, m := range r.Members {
			m.Online = m.Online && status.Online && r.NowMs-m.SeenMs+now-lastSeen < OfflineAfter.Milliseconds()
			status.Members = append(status.Members, m)
		}
		if err = tx.QueryRow("SELECT count(*) FROM outbox WHERE ack=0").Scan(&status.Waiting); err != nil {
			return err
		}
		rows, err := tx.Query(`SELECT command,task,kind,note,created,ack FROM outbox
            WHERE ack=0 OR note<>'' OR (kind='submit' AND NOT EXISTS(SELECT 1 FROM feed WHERE feed.task=outbox.task))
            ORDER BY ack=0 DESC,seq DESC LIMIT 50`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var m Transmission
			if err = rows.Scan(&m.ID, &m.Task, &m.Kind, &m.Note, &m.Created, &m.Ack); err != nil {
				rows.Close()
				return err
			}
			status.Transfers = append(status.Transfers, m)
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		rows, err = tx.Query("SELECT view FROM feed ORDER BY seq DESC LIMIT 80")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b []byte
			if err = rows.Scan(&b); err != nil {
				return err
			}
			v := new(wire.View)
			if proto.Unmarshal(b, v) != nil {
				return ErrInvalid
			}
			v.History, v.Candidates, v.Report = nil, nil, ""
			status.Tasks = append(status.Tasks, v)
		}
		return rows.Err()
	})
	return status, err
}
