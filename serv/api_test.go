package serv

import "testing"

func TestFreshInstallationHasSourcePolicyWithoutApplicationDB(t *testing.T) {
	conf, err := NewConfig("", "yaml")
	if err != nil {
		t.Fatal(err)
	}
	conf.DataDir = t.TempDir()
	svc, err := newGraphJinService(conf, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestService(svc)
	if svc.conf().Core.Sources == nil || svc.hasDatabaseConfigs() || svc.gj() == nil {
		t.Fatal("expected a source-aware system engine with no application database")
	}
}
