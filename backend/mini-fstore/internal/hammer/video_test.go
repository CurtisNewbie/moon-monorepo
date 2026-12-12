package hammer

import (
	"testing"

	"github.com/curtisnewbie/miso/miso"
)

func TestExtractFirstFrame(t *testing.T) {
	skipUnlessIT(t, "ffmpeg and a live, unexpired https://curtisnewbie.com temp key")
	err := ExtractFirstFrame(miso.EmptyRail(), "https://curtisnewbie.com/fstore/file/stream?key=aJTTmsD14AinbtZEJNHuWmnknEYLEQ",
		"/tmp/hammer_generated.png")
	if err != nil {
		t.Fatal(err)
	}
}

func TestExtractVideoPreviewGif(t *testing.T) {
	skipUnlessIT(t, "ffmpeg and a live, unexpired https://curtisnewbie.com temp key")
	err := BuildVideoPreviewGif(miso.EmptyRail(), "https://curtisnewbie.com/fstore/file/raw?key=R7Uk4FtCpcRne%2FLPoE5jEMjKP0CYqw",
		"/tmp/preview.gif")
	if err != nil {
		t.Fatal(err)
	}
}
