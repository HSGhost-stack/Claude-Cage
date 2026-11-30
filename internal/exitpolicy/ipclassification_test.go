package exitpolicy

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// proxyBIN contains one synthetic IPv4 range in the PX7 format. No database
// bytes or records from the vendor are used in the test.
func proxyBIN() []byte {
	const headerSize, columnCount = 64, 10
	const rowSize = 4 * columnCount
	data := make([]byte, headerSize+rowSize+4)
	data[0], data[1], data[2], data[29] = 7, columnCount, 26, 2
	binary.LittleEndian.PutUint32(data[5:], 1)
	binary.LittleEndian.PutUint32(data[9:], headerSize+1)
	binary.LittleEndian.PutUint32(data[headerSize:], 0x08080800)
	binary.LittleEndian.PutUint32(data[headerSize+rowSize:], 0x08080900)
	for i, field := range []string{
		"\x03RES", "\x02US\x0dUnited States", "\x01-", "\x01-",
		"\x0bExample ISP", "\x01-", "\x03ISP", "\x0515169", "\x0fExample Network",
	} {
		binary.LittleEndian.PutUint32(data[headerSize+4*(i+1):], uint32(len(data)))
		data = append(data, field...)
	}
	return data
}

func TestLookupIPClassification(t *testing.T) {
	path := filepath.Join(t.TempDir(), "IP2PROXY.BIN")
	if got := LookupIPClassification(t.Context(), path, "8.8.8.8"); got != nil {
		t.Fatalf("missing database gave %#v", got)
	}
	if err := os.WriteFile(path, proxyBIN(), 0o600); err != nil {
		t.Fatal(err)
	}
	want := IPClassification{
		NetworkDetails: NetworkDetails{ASN: 15169, Organization: "Example Network", ISP: "Example ISP", Source: "IP2Proxy"},
		CountryCode:    "US",
		UsageType:      "ISP",
		ProxyType:      "RES",
	}
	if got := LookupIPClassification(t.Context(), path, "8.8.8.8"); got == nil || *got != want {
		t.Fatalf("classification = %#v, want %#v", got, want)
	}
	for _, address := range []string{"8.8.9.1", "192.168.1.1", "invalid"} {
		if got := LookupIPClassification(t.Context(), path, address); got != nil {
			t.Fatalf("unclassified address %q gave %#v", address, got)
		}
	}

	broken := proxyBIN()
	broken[0] = 255
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LookupIPClassification(t.Context(), path, "8.8.8.8"); got != nil {
		t.Fatalf("invalid database gave %#v", got)
	}
}
