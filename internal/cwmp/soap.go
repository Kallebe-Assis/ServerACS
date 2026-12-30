// Package cwmp implementa o lado ACS do TR-069 (CWMP 1.0–1.4): envelope SOAP, autenticação Digest, sessão por
// cookie e a sequência de RPCs de uma sessão (roteiro §6 e §7).
package cwmp

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ParameterValue é um ParameterValueStruct (Name, Value e o xsi:type, quando a CPE manda).
type ParameterValue struct {
	Name  string `json:"n"`
	Value string `json:"v"`
	Type  string `json:"t,omitempty"`
}

// DeviceID identifica a CPE (DeviceIdStruct do Inform).
type DeviceID struct {
	Manufacturer string `xml:"Manufacturer" json:"manufacturer"`
	OUI          string `xml:"OUI" json:"oui"`
	ProductClass string `xml:"ProductClass" json:"product_class"`
	SerialNumber string `xml:"SerialNumber" json:"serial_number"`
}

// Inform é o pedido que abre toda sessão.
type Inform struct {
	DeviceID     DeviceID
	Events       []string // "0 BOOTSTRAP", "1 BOOT", "2 PERIODIC", "6 CONNECTION REQUEST", "8 DIAGNOSTICS COMPLETE", "M Reboot"…
	CommandKeys  []string
	MaxEnvelopes int
	CurrentTime  string
	RetryCount   int
	Params       []ParameterValue
}

// Fault é um SOAP Fault com o detalhe CWMP (código 9xxx).
type Fault struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Params  []string `json:"params,omitempty"` // parâmetros que a CPE recusou, com o código de cada um
}

func (f *Fault) Error() string { return "CWMP " + f.Code + ": " + f.Message }

// Message é um envelope recebido da CPE, já decodificado.
type Message struct {
	ID     string // cwmp:ID do cabeçalho (repetido na resposta)
	Method string // nome local do primeiro elemento do Body ("Inform", "GetParameterValuesResponse", "Fault"…)
	Inform *Inform
	Params []ParameterValue // GetParameterValuesResponse
	Status int              // SetParameterValuesResponse / DownloadResponse…: 0 = aplicado, 1 = aceito, aplica depois
	Object string           // AddObjectResponse: número do objeto criado
	Key    string           // TransferComplete: CommandKey do Download
	Fault  *Fault
	Raw    []byte // corpo do método (para os que não tratamos)
}

// xml genérico: encoding/xml compara só o nome local quando a tag não tem namespace, o que serve a todos os
// prefixos que as CPEs usam (soap/soapenv/SOAP-ENV, cwmp com urn:dslforum-org:cwmp-1-0..1-4).
type pvXML struct {
	Name  string `xml:"Name"`
	Value struct {
		Type string `xml:"type,attr"`
		Text string `xml:",chardata"`
	} `xml:"Value"`
}

type informXML struct {
	DeviceID DeviceID `xml:"DeviceId"`
	Event    struct {
		Events []struct {
			Code string `xml:"EventCode"`
			Key  string `xml:"CommandKey"`
		} `xml:"EventStruct"`
	} `xml:"Event"`
	MaxEnvelopes  int    `xml:"MaxEnvelopes"`
	CurrentTime   string `xml:"CurrentTime"`
	RetryCount    int    `xml:"RetryCount"`
	ParameterList struct {
		Items []pvXML `xml:"ParameterValueStruct"`
	} `xml:"ParameterList"`
}

type gpvRespXML struct {
	ParameterList struct {
		Items []pvXML `xml:"ParameterValueStruct"`
	} `xml:"ParameterList"`
}

type transferXML struct {
	CommandKey  string `xml:"CommandKey"`
	FaultStruct struct {
		Code   string `xml:"FaultCode"`
		String string `xml:"FaultString"`
	} `xml:"FaultStruct"`
}

type statusXML struct {
	Status int    `xml:"Status"`
	Object string `xml:"InstanceNumber"`
}

type faultXML struct {
	FaultCode   string `xml:"faultcode"`
	FaultString string `xml:"faultstring"`
	Detail      struct {
		Fault struct {
			Code   string `xml:"FaultCode"`
			String string `xml:"FaultString"`
			Params []struct {
				Name   string `xml:"ParameterName"`
				Code   string `xml:"FaultCode"`
				String string `xml:"FaultString"`
			} `xml:"SetParameterValuesFault"`
		} `xml:"Fault"`
	} `xml:"detail"`
}

// ErrEmpty: POST vazio (a CPE não tem mais nada a pedir e espera o próximo RPC do ACS).
var ErrEmpty = errors.New("corpo vazio")

// Parse decodifica um envelope. Corpo vazio devolve ErrEmpty.
func Parse(body []byte) (*Message, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, ErrEmpty
	}
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = false
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil } // ISO-8859-1 de CPEs antigas: ASCII basta
	m := &Message{}
	inHeader, inBody := false, false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("XML inválido: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			if ee, ok := tok.(xml.EndElement); ok {
				switch ee.Name.Local {
				case "Header":
					inHeader = false
				case "Body":
					inBody = false
				}
			}
			continue
		}
		switch {
		case se.Name.Local == "Header":
			inHeader = true
		case se.Name.Local == "Body":
			inBody = true
		case inHeader && se.Name.Local == "ID":
			var s string
			if err := dec.DecodeElement(&s, &se); err == nil {
				m.ID = strings.TrimSpace(s)
			}
		case inBody && m.Method == "":
			m.Method = se.Name.Local
			if err := decodeMethod(dec, &se, m); err != nil {
				return nil, fmt.Errorf("%s: %w", m.Method, err)
			}
			return m, nil
		}
	}
	if m.Method == "" {
		return nil, errors.New("envelope SOAP sem método no Body")
	}
	return m, nil
}

func decodeMethod(dec *xml.Decoder, se *xml.StartElement, m *Message) error {
	switch m.Method {
	case "Inform":
		var x informXML
		if err := dec.DecodeElement(&x, se); err != nil {
			return err
		}
		in := &Inform{DeviceID: x.DeviceID, MaxEnvelopes: x.MaxEnvelopes, CurrentTime: x.CurrentTime, RetryCount: x.RetryCount}
		in.DeviceID.SerialNumber = strings.TrimSpace(in.DeviceID.SerialNumber)
		in.DeviceID.OUI = strings.ToUpper(strings.TrimSpace(in.DeviceID.OUI))
		in.DeviceID.Manufacturer = strings.TrimSpace(in.DeviceID.Manufacturer)
		in.DeviceID.ProductClass = strings.TrimSpace(in.DeviceID.ProductClass)
		for _, e := range x.Event.Events {
			in.Events = append(in.Events, strings.TrimSpace(e.Code))
			in.CommandKeys = append(in.CommandKeys, strings.TrimSpace(e.Key))
		}
		in.Params = convPV(x.ParameterList.Items)
		m.Inform = in
	case "GetParameterValuesResponse":
		var x gpvRespXML
		if err := dec.DecodeElement(&x, se); err != nil {
			return err
		}
		m.Params = convPV(x.ParameterList.Items)
	case "TransferComplete", "AutonomousTransferComplete":
		var x transferXML
		if err := dec.DecodeElement(&x, se); err != nil {
			return err
		}
		m.Key = strings.TrimSpace(x.CommandKey)
		if c := strings.TrimSpace(x.FaultStruct.Code); c != "" && c != "0" {
			m.Fault = &Fault{Code: c, Message: strings.TrimSpace(x.FaultStruct.String)}
		}
	case "SetParameterValuesResponse", "AddObjectResponse", "DeleteObjectResponse", "DownloadResponse":
		var x statusXML
		if err := dec.DecodeElement(&x, se); err != nil {
			return err
		}
		m.Status, m.Object = x.Status, strings.TrimSpace(x.Object)
	case "Fault":
		var x faultXML
		if err := dec.DecodeElement(&x, se); err != nil {
			return err
		}
		f := &Fault{Code: strings.TrimSpace(x.Detail.Fault.Code), Message: strings.TrimSpace(x.Detail.Fault.String)}
		if f.Code == "" {
			f.Code = strings.TrimSpace(x.FaultCode)
		}
		if f.Message == "" {
			f.Message = strings.TrimSpace(x.FaultString)
		}
		for _, p := range x.Detail.Fault.Params {
			f.Params = append(f.Params, strings.TrimSpace(p.Name)+" ("+strings.TrimSpace(p.Code)+")")
		}
		m.Fault = f
	default:
		var raw struct {
			Inner []byte `xml:",innerxml"`
		}
		if err := dec.DecodeElement(&raw, se); err != nil {
			return err
		}
		m.Raw = raw.Inner
	}
	return nil
}

func convPV(items []pvXML) []ParameterValue {
	out := make([]ParameterValue, 0, len(items))
	for _, it := range items {
		t := it.Value.Type
		if i := strings.IndexByte(t, ':'); i >= 0 {
			t = t[i+1:]
		}
		out = append(out, ParameterValue{Name: strings.TrimSpace(it.Name), Value: strings.TrimSpace(it.Value.Text), Type: t})
	}
	return out
}

// ---- respostas e pedidos do ACS ----

const envHead = `<?xml version="1.0" encoding="UTF-8"?>
<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/" xmlns:soapenc="http://schemas.xmlsoap.org/soap/encoding/" xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:cwmp="urn:dslforum-org:cwmp-1-0">
<soapenv:Header><cwmp:ID soapenv:mustUnderstand="1">%s</cwmp:ID></soapenv:Header>
<soapenv:Body>`

const envTail = "</soapenv:Body>\n</soapenv:Envelope>"

func esc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func envelope(id, body string) []byte {
	return []byte(fmt.Sprintf(envHead, esc(id)) + body + envTail)
}

// InformResponse responde o Inform (MaxEnvelopes = 1).
func InformResponse(id string) []byte {
	return envelope(id, "<cwmp:InformResponse><MaxEnvelopes>1</MaxEnvelopes></cwmp:InformResponse>")
}

// SimpleResponse responde métodos que a CPE chama sem argumentos de volta (TransferCompleteResponse…).
func SimpleResponse(id, method string) []byte {
	return envelope(id, "<cwmp:"+method+"/>")
}

// GetRPCMethodsResponse: o que este ACS aceita da CPE.
func GetRPCMethodsResponse(id string) []byte {
	ms := []string{"Inform", "GetRPCMethods", "TransferComplete", "AutonomousTransferComplete"}
	var b strings.Builder
	fmt.Fprintf(&b, `<cwmp:GetRPCMethodsResponse><MethodList soapenc:arrayType="xsd:string[%d]">`, len(ms))
	for _, m := range ms {
		b.WriteString("<string>" + m + "</string>")
	}
	b.WriteString("</MethodList></cwmp:GetRPCMethodsResponse>")
	return envelope(id, b.String())
}

// GetParameterValues pede nomes completos ou parciais (terminados em ".").
func GetParameterValues(id string, names []string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, `<cwmp:GetParameterValues><ParameterNames soapenc:arrayType="xsd:string[%d]">`, len(names))
	for _, n := range names {
		b.WriteString("<string>" + esc(n) + "</string>")
	}
	b.WriteString("</ParameterNames></cwmp:GetParameterValues>")
	return envelope(id, b.String())
}

// SetParameterValues grava valores (Type sem prefixo: "unsignedInt", "boolean", "string"…).
func SetParameterValues(id string, params []ParameterValue, key string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, `<cwmp:SetParameterValues><ParameterList soapenc:arrayType="cwmp:ParameterValueStruct[%d]">`, len(params))
	for _, p := range params {
		t := p.Type
		if t == "" {
			t = "string"
		}
		fmt.Fprintf(&b, `<ParameterValueStruct><Name>%s</Name><Value xsi:type="xsd:%s">%s</Value></ParameterValueStruct>`, esc(p.Name), esc(t), esc(p.Value))
	}
	fmt.Fprintf(&b, "</ParameterList><ParameterKey>%s</ParameterKey></cwmp:SetParameterValues>", esc(key))
	return envelope(id, b.String())
}

// AddObject cria uma instância (path termina em "."); a CPE responde com o número dela.
func AddObject(id, path, key string) []byte {
	return envelope(id, "<cwmp:AddObject><ObjectName>"+esc(path)+"</ObjectName><ParameterKey>"+esc(key)+"</ParameterKey></cwmp:AddObject>")
}

// DeleteObject apaga uma instância.
func DeleteObject(id, path, key string) []byte {
	return envelope(id, "<cwmp:DeleteObject><ObjectName>"+esc(path)+"</ObjectName><ParameterKey>"+esc(key)+"</ParameterKey></cwmp:DeleteObject>")
}

// Reboot pede reinício (a CPE manda "M Reboot" com a CommandKey no próximo Inform).
func Reboot(id, key string) []byte {
	return envelope(id, "<cwmp:Reboot><CommandKey>"+esc(key)+"</CommandKey></cwmp:Reboot>")
}

// FactoryReset pede a volta ao padrão de fábrica.
func FactoryReset(id string) []byte {
	return envelope(id, "<cwmp:FactoryReset/>")
}

// Download manda a CPE baixar e gravar um firmware (o fim vem no TransferComplete, com a mesma CommandKey).
func Download(id, key, url, file string, size int64) []byte {
	return envelope(id, "<cwmp:Download><CommandKey>"+esc(key)+"</CommandKey><FileType>1 Firmware Upgrade Image</FileType><URL>"+esc(url)+
		"</URL><Username></Username><Password></Password><FileSize>"+strconv.FormatInt(size, 10)+"</FileSize><TargetFileName>"+esc(file)+
		"</TargetFileName><DelaySeconds>0</DelaySeconds><SuccessURL></SuccessURL><FailureURL></FailureURL></cwmp:Download>")
}

// FaultResponse devolve um Fault do ACS para um pedido da CPE que não aceitamos (8000 = método não suportado).
func FaultResponse(id, code, msg string) []byte {
	return envelope(id, `<soapenv:Fault><faultcode>Client</faultcode><faultstring>CWMP fault</faultstring><detail><cwmp:Fault><FaultCode>`+esc(code)+`</FaultCode><FaultString>`+esc(msg)+`</FaultString></cwmp:Fault></detail></soapenv:Fault>`)
}

// HasEvent diz se o Inform trouxe o evento (compara o começo: "1 BOOT", "M Reboot"…).
func (in *Inform) HasEvent(code string) bool {
	for _, e := range in.Events {
		if strings.EqualFold(e, code) {
			return true
		}
	}
	return false
}

// Param devolve o valor de um parâmetro do Inform.
func (in *Inform) Param(name string) (string, bool) {
	for _, p := range in.Params {
		if p.Name == name {
			return p.Value, true
		}
	}
	return "", false
}

// Root diz o modelo de dados pela raiz dos parâmetros: "InternetGatewayDevice." (TR-098) ou "Device." (TR-181).
func (in *Inform) Root() string {
	for _, p := range in.Params {
		if strings.HasPrefix(p.Name, "InternetGatewayDevice.") {
			return "InternetGatewayDevice."
		}
		if strings.HasPrefix(p.Name, "Device.") {
			return "Device."
		}
	}
	return "InternetGatewayDevice."
}

// DataModel: "tr098" ou "tr181".
func DataModel(root string) string {
	if root == "Device." {
		return "tr181"
	}
	return "tr098"
}
