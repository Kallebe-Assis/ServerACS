package store

import (
	"context"
	"log"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/drivers"
)

// LoadDrivers lê os drivers enviados pelo provedor (tabela device_drivers, source=upload) para o registro.
func (s *Store) LoadDrivers(ctx context.Context, reg *drivers.Registry) error {
	rows, err := s.DB.Query(ctx, `SELECT definition FROM device_drivers WHERE source='upload' ORDER BY priority DESC, slug`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var list []*drivers.Driver
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		d, err := drivers.Parse(raw)
		if err != nil {
			log.Printf("drivers: ignorando driver inválido no banco: %v", err)
			continue
		}
		d.Source = "upload"
		list = append(list, d)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	reg.SetUploaded(list)
	return nil
}

// WatchDrivers relê os drivers a cada minuto (o painel grava; cwmp e worker leem).
func (s *Store) WatchDrivers(ctx context.Context, reg *drivers.Registry) {
	if err := s.LoadDrivers(ctx, reg); err != nil {
		log.Printf("drivers: %v", err)
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.LoadDrivers(ctx, reg); err != nil {
				log.Printf("drivers: %v", err)
			}
		}
	}
}
