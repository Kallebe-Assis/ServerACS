package cwmp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const sampleInform = `<?xml version="1.0" encoding="UTF-8"?>
<SOAP-ENV:Envelope xmlns:SOAP-ENV="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="urn:dslforum-org:cwmp-1-2" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
<SOAP-ENV:Header><cwmp:ID SOAP-ENV:mustUnderstand="1">42</cwmp:ID></SOAP-ENV:Header>
<SOAP-ENV:Body><cwmp:Inform>
<DeviceId><Manufacturer>ZTE</Manufacturer><OUI>a0b1c2</OUI><ProductClass>F670L</ProductClass><SerialNumber>ZTEG12345678</SerialNumber></DeviceId>
<Event><EventStruct><EventCode>2 PERIODIC</EventCode><CommandKey></CommandKey></EventStruct><EventStruct><EventCode>1 BOOT</EventCode><CommandKey/></EventStruct></Event>
<MaxEnvelopes>1</MaxEnvelopes><CurrentTime>2026-12-17T10:00:00</CurrentTime><RetryCount>0</RetryCount>
<ParameterList><ParameterValueStruct><Name>InternetGatewayDevice.DeviceInfo.SoftwareVersion</Name><Value xsi:type="xsd:string">V9.0.10P1N8</Value></ParameterValueStruct>
<ParameterValueStruct><Name>InternetGatewayDevice.ManagementServer.ConnectionRequestURL</Name><Value xsi:type="xsd:string">http://100.64.1.2:7547/abc</Value></ParameterValueStruct></ParameterList>
</cwmp:Inform></SOAP-ENV:Body></SOAP-ENV:Envelope>`

func TestParseInform(t *testing.T) {
	m, err := Parse([]byte(sampleInform))
	if err != nil {
		t.Fatal(err)
	}
	if m.Method != "Inform" || m.ID != "42" || m.Inform == nil {
		t.Fatalf("mensagem errada: %+v", m)
	}
	in := m.Inform
	if in.DeviceID.OUI != "A0B1C2" || in.DeviceID.SerialNumber != "ZTEG12345678" || in.DeviceID.ProductClass != "F670L" {
		t.Fatalf("DeviceId: %+v", in.DeviceID)
	}
	if !in.HasEvent("1 BOOT") || !in.HasEvent("2 PERIODIC") || in.HasEvent("0 BOOTSTRAP") {
		t.Fatalf("eventos: %v", in.Events)
	}
	if v, _ := in.Param("InternetGatewayDevice.DeviceInfo.SoftwareVersion"); v != "V9.0.10P1N8" {
		t.Fatalf("parâmetro: %q", v)
	}
	if in.Root() != "InternetGatewayDevice." || DataModel(in.Root()) != "tr098" {
		t.Fatal("modelo de dados")
	}
	if p := in.Params[0]; p.Type != "string" {
		t.Fatalf("tipo: %q", p.Type)
	}
}

func TestParseOthers(t *testing.T) {
	if _, err := Parse([]byte("  \n")); err != ErrEmpty {
		t.Fatal("vazio deveria ser ErrEmpty")
	}
	gpv := `<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="urn:dslforum-org:cwmp-1-0"><soap:Header><cwmp:ID>7</cwmp:ID></soap:Header><soap:Body>
	<cwmp:GetParameterValuesResponse><ParameterList><ParameterValueStruct><Name>A.B</Name><Value>1</Value></ParameterValueStruct><ParameterValueStruct><Name>A.C</Name><Value>&lt;x&gt;</Value></ParameterValueStruct></ParameterList></cwmp:GetParameterValuesResponse></soap:Body></soap:Envelope>`
	m, err := Parse([]byte(gpv))
	if err != nil || m.Method != "GetParameterValuesResponse" || len(m.Params) != 2 || m.Params[1].Value != "<x>" {
		t.Fatalf("GPV: %v %+v", err, m)
	}
	fault := `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><s:Fault><faultcode>Client</faultcode><faultstring>CWMP fault</faultstring>
	<detail><cwmp:Fault xmlns:cwmp="urn:dslforum-org:cwmp-1-0"><FaultCode>9005</FaultCode><FaultString>Invalid parameter name</FaultString></cwmp:Fault></detail></s:Fault></s:Body></s:Envelope>`
	m, err = Parse([]byte(fault))
	if err != nil || m.Fault == nil || m.Fault.Code != "9005" {
		t.Fatalf("fault: %v %+v", err, m)
	}
	spv := `<s:Envelope xmlns:s="x"><s:Body><cwmp:SetParameterValuesResponse xmlns:cwmp="y"><Status>1</Status></cwmp:SetParameterValuesResponse></s:Body></s:Envelope>`
	if m, err = Parse([]byte(spv)); err != nil || m.Status != 1 {
		t.Fatalf("spv: %v %+v", err, m)
	}
}

func TestBuilders(t *testing.T) {
	b := string(SetParameterValues("1", []ParameterValue{{Name: "X.Y", Value: "a&b", Type: "unsignedInt"}}, "k"))
	if !strings.Contains(b, `xsi:type="xsd:unsignedInt">a&amp;b<`) || !strings.Contains(b, "cwmp:ParameterValueStruct[1]") {
		t.Fatal(b)
	}
	// o que montamos precisa ser lido de volta pelo nosso próprio parser (mesmo XML que a CPE recebe)
	if m, err := Parse(GetParameterValues("9", []string{"A.", "B."})); err != nil || m.Method != "GetParameterValues" || m.ID != "9" {
		t.Fatalf("%v %+v", err, m)
	}
}

func TestDigestRoundTrip(t *testing.T) {
	a := &Auth{User: "acs", Pass: "s3nha", Secret: []byte("segredo")}
	rec := httptest.NewRecorder()
	a.Challenge(rec)
	ch := rec.Header().Get("WWW-Authenticate")
	if rec.Code != 401 || !strings.HasPrefix(ch, "Digest ") {
		t.Fatal(ch)
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Header.Set("Authorization", DigestAuthorization(ch, "POST", "/", "acs", "s3nha"))
	if !a.Check(r) {
		t.Fatal("digest válido recusado")
	}
	r.Header.Set("Authorization", DigestAuthorization(ch, "POST", "/", "acs", "errada"))
	if a.Check(r) {
		t.Fatal("senha errada aceita")
	}
	r.SetBasicAuth("acs", "s3nha")
	if a.Check(r) {
		t.Fatal("Basic aceito sem permissão")
	}
	a.AllowBasic = true
	if !a.Check(r) {
		t.Fatal("Basic permitido recusado")
	}
	if (&Auth{}).Check(httptest.NewRequest("POST", "/", nil)) != true {
		t.Fatal("sem credenciais configuradas deveria aceitar")
	}
}
