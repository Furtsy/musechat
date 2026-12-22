package hatch

import "testing"

func TestWakeStatusError(t *testing.T) {
	if err := wakeStatusError(500, false); err == nil || err.Error() != "Muse VM wake failed with HTTP 500" {
		t.Fatalf("wake error = %v", err)
	}
	for _, status := range []int{401, 403} {
		if err := wakeStatusError(status, false); err == nil || err.Error() != "the stored session is no longer valid; run `musechat login` again" {
			t.Fatalf("status %d error = %v", status, err)
		}
	}
	if err := wakeStatusError(200, true); err != nil {
		t.Fatalf("success error = %v", err)
	}
}

func TestParsePageFields(t *testing.T) {
	page := `<script>self.__next_f.push([1,"{\"gatewayUrl\":\"wss://abc-123.metaaivm.com/\",\"vmName\":\"abc-123\",\"authToken\":\"token-1\",\"notaryToken\":\"notary-1\",\"viewerLocale\":\"en-US\"}"])</script>`
	fields := ParsePageFields(page)
	if fields.GatewayURL != "wss://abc-123.metaaivm.com/" {
		t.Fatalf("gateway = %q", fields.GatewayURL)
	}
	if fields.VMName != "abc-123" || fields.AuthToken != "token-1" || fields.NotaryToken != "notary-1" {
		t.Fatalf("fields = %#v", fields)
	}
	if VMIDFromGateway(fields.GatewayURL) != "abc-123" {
		t.Fatalf("vm id = %q", VMIDFromGateway(fields.GatewayURL))
	}
}

func TestParsePageFallbackGateway(t *testing.T) {
	fields := ParsePageFields(`some text wss://vm-42.metaaivm.com/ more text`)
	if fields.GatewayURL != "wss://vm-42.metaaivm.com/" {
		t.Fatalf("gateway = %q", fields.GatewayURL)
	}
}

func TestValidGateway(t *testing.T) {
	ok := []string{"wss://abc-123.metaaivm.com/"}
	bad := []string{"ws://abc.metaaivm.com/", "wss://evil.com/", "wss://metaaivm.com.evil.com/", "wss://metaaivm.com/", "https://abc.metaaivm.com/", "wss://a@abc.metaaivm.com/", "wss://abc.metaaivm.com:8443/"}
	for _, g := range ok {
		if !ValidGateway(g) {
			t.Errorf("want valid: %s", g)
		}
	}
	for _, g := range bad {
		if ValidGateway(g) {
			t.Errorf("want invalid: %s", g)
		}
	}
}
