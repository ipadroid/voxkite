package wake

import "testing"

func TestPhraseValidation(t *testing.T) {
	p := Defaults()
	if p.Validate() != nil {
		t.Fatal("defaults invalid")
	}
	p.EN.Finish = "  all   DONE "
	p.EN.Cancel = "all done"
	if e := p.Validate(); e == nil || e.Field != "en.cancel" || e.Code != "duplicate" {
		t.Fatal(e)
	}
	p = Defaults()
	p.ZH.Wake = "开始"
	if p.Validate() == nil {
		t.Fatal("accepted short wake phrase")
	}
	p = Defaults()
	p.EN.Cancel = "stop dictation"
	if p.Validate() == nil {
		t.Fatal("alias collision")
	}
	p = Defaults()
	p.ZH.Finish = "到此为止"
	p.EN.Cancel = "Discard my words"
	if e := p.Validate(); e != nil {
		t.Fatal(e)
	}
}
