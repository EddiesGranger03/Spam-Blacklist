package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"os"
)

// main sinh file CSV dữ liệu giả để test import.
func main() {
	n := flag.Int("n", 1000000, "số dòng")
	out := flag.String("out", "data.csv", "file đầu ra")
	urlRatio := flag.Float64("url", 0.3, "tỉ lệ dòng URL (còn lại là SĐT)")
	seed := flag.Int64("seed", 1, "seed ngẫu nhiên")
	urlShapes := flag.Bool("url-shapes", false, "URL đa dạng: 40% domain, 40% prefix nhiều tầng, 20% exact có query (thay vì chỉ domain)")
	homoglyph := flag.Bool("homoglyph", false, "chỉ sinh domain giả mạo thương hiệu bằng ký tự nhìn giống (faceb00k.com, fаcebook.com)")
	flag.Parse()

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}

	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	defer w.Flush()

	rng := rand.New(rand.NewSource(*seed)) // #nosec G404 -- sinh dữ liệu giả để test, cần tái lập được theo seed
	cats := []string{"spam", "scam", "phishing", "malware", "telemarketing"}
	fmt.Fprintln(w, "type,value,match_type,category,risk_score,source,note")

	if *homoglyph {
		written, err := writeHomoglyphs(w, *n)
		if err != nil {
			log.Print(err)
		}

		log.Printf("đã ghi %d domain giả mạo vào %s", written, *out)

		return
	}

	for i := 0; i < *n; i++ {
		cat, risk := cats[rng.Intn(len(cats))], 30+rng.Intn(70)

		if rng.Float64() < *urlRatio {
			if *urlShapes {
				switch r := rng.Intn(10); {
				case r < 4:
					fmt.Fprintf(w, "url,bad%d.xyz,domain,%s,%d,gencsv,\n", i, cat, risk)
				case r < 8:
					fmt.Fprintf(w, "url,pfx%d.com/a%d/b%d/c%d,prefix,%s,%d,gencsv,\n", i, i%97, i%89, i%83, cat, risk)
				default:
					fmt.Fprintf(w, "url,ex%d.net/p/f%d.html?id=%d,exact,%s,%d,gencsv,\n", i, i, i%1000, cat, risk)
				}

				continue
			}

			fmt.Fprintf(w, "url,host-%d.example-spam.com,domain,%s,%d,gencsv,\n", i, cat, risk)
		} else {
			fmt.Fprintf(w, "phone,09%08d,,%s,%d,gencsv,\n", rng.Intn(100000000), cat, risk)
		}
	}

	log.Printf("đã ghi %d dòng vào %s", *n, *out)
}
