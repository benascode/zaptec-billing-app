package billing

import (
	"fmt"
	"strings"

	"github.com/benascode/zaptec-billing-app/go/internal/qrbill"
)

// Reference returns the payment reference of one invoice: prefix (digits,
// may be empty), customer number and period (YYYYMM). With a QR-IBAN it is
// a QR reference (the customer number padded to fill 26 digits, plus the
// check digit), otherwise a creditor reference (ISO 11649, the customer
// number padded to six digits).
func Reference(iban, prefix string, customer int64, m Month) (string, error) {
	if strings.Trim(prefix, "0123456789") != "" {
		return "", fmt.Errorf("reference prefix %q: digits only", prefix)
	}
	if customer < 1 {
		return "", fmt.Errorf("customer number %d: must be positive", customer)
	}
	period := fmt.Sprintf("%04d%02d", m.Year, int(m.Month))
	if qrbill.IsQRIBAN(iban) {
		width := 26 - len(prefix) - len(period)
		number := fmt.Sprint(customer)
		if len(number) > width {
			return "", fmt.Errorf("customer number %d and prefix %q do not fit into a QR reference", customer, prefix)
		}
		return qrbill.QRReference(prefix + strings.Repeat("0", width-len(number)) + number + period)
	}
	return qrbill.CreditorReference(fmt.Sprintf("%s%06d%s", prefix, customer, period))
}
