package api

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	macSep  = strings.NewReplacer(":", "", "-", "", ".", "")
	macPart = regexp.MustCompile(`^[0-9a-f]{4,12}$`)
)

// searchCPE monta a busca de CPEs: cada palavra precisa aparecer em algum dos campos ("mercusys mr30g"). O MAC vale
// com dois-pontos, traço, ponto ou nada. strpos em vez de LIKE: % e _ são letras comuns (há login com _).
func searchCPE(q string, args []any) (string, []any) {
	words := strings.Fields(strings.ToLower(strings.ReplaceAll(q, "\x00", "")))
	if len(words) > 8 {
		words = words[:8]
	}
	cond := []string{"true"}
	for _, w := range words {
		args = append(args, w)
		n := "$" + strconv.Itoa(len(args))
		c := `strpos(lower(concat_ws(' ', c.serial_number, c.pppoe_username, c.mac_wan, host(c.remote_ip), host(c.cgnat_ip), c.manufacturer, c.product_class, sb.name)), ` + n + `) > 0`
		if m := macSep.Replace(w); macPart.MatchString(m) {
			args = append(args, m)
			c = `(` + c + ` OR strpos(translate(lower(c.mac_wan), ':-.', ''), $` + strconv.Itoa(len(args)) + `) > 0)`
		}
		cond = append(cond, c)
	}
	return strings.Join(cond, " AND "), args
}
