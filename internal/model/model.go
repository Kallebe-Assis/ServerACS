// Package model tem as mensagens que a porta CWMP publica na fila e os workers gravam no banco.
package model

import (
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
)

// Inform: chegou um Inform (abre sessão).
type Inform struct {
	Dev       cwmp.DeviceID         `json:"dev"`
	Events    []string              `json:"events"`
	Params    []cwmp.ParameterValue `json:"params"`
	RemoteIP  string                `json:"remote_ip"`
	TS        time.Time             `json:"ts"`
	DataModel string                `json:"data_model"`
	Driver    string                `json:"driver"`
}

// Collect: resposta do GetParameterValues da coleta.
type Collect struct {
	Dev       cwmp.DeviceID         `json:"dev"`
	Params    []cwmp.ParameterValue `json:"params"`
	TS        time.Time             `json:"ts"`
	DataModel string                `json:"data_model"`
	Driver    string                `json:"driver"`
}

// Settings: resultado das gravações da v1 (intervalo de informe e credenciais de Connection Request).
type Settings struct {
	Dev             cwmp.DeviceID `json:"dev"`
	InformInterval  int           `json:"inform_interval,omitempty"`  // valor gravado (ok) ou lido
	DesiredInterval int           `json:"desired_interval,omitempty"` // o que o ACS quer
	IntervalState   string        `json:"interval_state,omitempty"`   // set | refused
	ConnReqUser     string        `json:"conn_req_user,omitempty"`
	ConnReqPassEnc  []byte        `json:"conn_req_pass_enc,omitempty"`
	ConnReqState    string        `json:"conn_req_state,omitempty"` // set | refused
	Fault           string        `json:"fault,omitempty"`
}
