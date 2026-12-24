package kanban

import "testing"

func TestAcceptanceDefinitionDigestIgnoresEvidenceButTracksCriteria(t *testing.T) {
	criterion := &Comment{ID: 1, Ext: `{"acceptance":{"criterion":{"id":"example","assertion":"first assertion"}}}`}
	a, e := AcceptanceDefinitionDigest([]*Comment{criterion})
	if e != nil || a == "" {
		t.Fatal(a, e)
	}
	evidence := &Comment{ID: 2, Ext: `{"acceptance":{"evidence":{"outcome":"passed","scope":{"criterion_id":"example","assertion":"first assertion","target":{"revision":"a","binary":"go-test","parameters":"-race"}}}}}`}
	b, e := AcceptanceDefinitionDigest([]*Comment{criterion, evidence})
	if e != nil || a != b {
		t.Fatal("test observations changed immutable acceptance definition", a, b, e)
	}
	amended := &Comment{ID: 3, Ext: `{"acceptance":{"criterion":{"id":"example","assertion":"changed user assertion"}}}`}
	c, e := AcceptanceDefinitionDigest([]*Comment{criterion, evidence, amended})
	if e != nil || c == a {
		t.Fatal("changed criterion did not invalidate acceptance contract", a, c, e)
	}
}
