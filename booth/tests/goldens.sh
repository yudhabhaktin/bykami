#!/bin/sh
# From repo root: sh booth/tests/goldens.sh. Only the temporary copy is instrumented.
set -eu
out="$PWD/booth/tests/Bykami.Booth.Imaging.Tests/Golden"
tmp=$(mktemp -d)
mkdir -p "$out" "$tmp/internal"
cp agent/go.mod agent/go.sum "$tmp/"
cp -R agent/internal/compose "$tmp/internal/"
mkdir "$tmp/internal/derive"
cp agent/internal/derive/derive.go "$tmp/internal/derive/"
mkdir "$tmp/internal/printer"
cp agent/internal/printer/printer.go "$tmp/internal/printer/"
cd "$tmp"
sed 's/if err := writeJPEG(sheet, dest)/if err := dump(sheet, dest)/' internal/compose/compose.go > patched
mv patched internal/compose/compose.go
cat >> internal/compose/compose.go <<'GO'

var base []byte
func dump(img *image.RGBA, dest string) error {
 if strings.HasSuffix(dest,"-asli.png") { base=append([]byte(nil),img.Pix...) } else {
  // Store RGB residuals modulo 256 against asli, retaining opaque alpha.
  for i:=range img.Pix { if i%4!=3 { img.Pix[i]-=base[i] } }
 }
 f,e:=os.Create(dest); if e!=nil{return e}; defer f.Close()
 return png.Encode(f,img)
}
GO
cat > main.go <<'GO'
package main
import("image";"image/color";"image/jpeg";"os";"fmt";"bytes"
"github.com/bhaktiyudha/bykami/agent/internal/compose"
"github.com/bhaktiyudha/bykami/agent/internal/derive")
func check(e error){if e!=nil{panic(e)}}
func main(){
 check(os.Chdir(os.Args[1]))
 photos:=[]string{}
 for i:=0;i<7;i++{
  w,h:=256,192
  if i%2==1{w,h=h,w}
  if i==6{w,h=3072,2048}
  img:=image.NewRGBA(image.Rect(0,0,w,h))
  for y:=0;y<h;y++{for x:=0;x<w;x++{
   v:=uint8(32+i*13+(x/8)*192/w+(y/8)*192/h)
   img.SetRGBA(x,y,color.RGBA{v,v+uint8(i*6),v-uint8(i*9),255})
  }}
  var buf bytes.Buffer
  check(jpeg.Encode(&buf,img,&jpeg.Options{Quality:95}))
  p:=fmt.Sprintf("%d.jpg",i)
  b:=buf.Bytes()
  if i==6 { b=append([]byte("\xff\xd8\xff\xe1\x00\x16Exif\x00\x00II\x2a\x00\x08\x00\x00\x00\x00\x00\x00\x00\x00\x00"),b[2:]...) } else {photos=append(photos,p)}
  check(os.WriteFile(p,b,0644))
 }
 _,e:=derive.File("6.jpg","derived.jpg",derive.Options{});check(e)
 ts,e:=compose.Builtin();check(e)
 for _,t:=range ts{for _,f:=range compose.Filters{_,e=t.Sheet(photos,f,t.ID+"-"+f.ID+".png");check(e)}}
}
GO
GOWORK=off go run . "$out"
