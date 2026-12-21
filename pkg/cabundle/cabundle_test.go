// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package cabundle_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/cabundle"
)

// writeCert writes a freshly generated self-signed certificate as PEM and returns its path.
func writeCert(dir, name string) string {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "cabundle-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	path := filepath.Join(dir, name)
	body := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	gomega.Expect(os.WriteFile(path, body, 0o600)).To(gomega.Succeed())
	return path
}

var _ = ginkgo.Describe("cabundle.Resolve", func() {
	var dir string

	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
		previous := cabundle.CandidatePaths
		ginkgo.DeferCleanup(func() { cabundle.CandidatePaths = previous })
	})

	ginkgo.It("prefers a valid $SSL_CERT_FILE over the platform paths", func() {
		env := writeCert(dir, "env.pem")
		platform := writeCert(dir, "platform.pem")
		cabundle.CandidatePaths = []string{platform}
		got := cabundle.Resolve(func(key string) string {
			if key == "SSL_CERT_FILE" {
				return env
			}
			return ""
		})
		gomega.Expect(got).To(gomega.Equal(env))
	})

	ginkgo.It("falls through a dud $SSL_CERT_FILE to the first parsing platform path", func() {
		dud := filepath.Join(dir, "dud.pem")
		gomega.Expect(os.WriteFile(dud, []byte("not a certificate\n"), 0o600)).To(gomega.Succeed())
		missing := filepath.Join(dir, "missing.pem")
		good := writeCert(dir, "good.pem")
		cabundle.CandidatePaths = []string{missing, dud, good}
		got := cabundle.Resolve(func(string) string { return dud })
		gomega.Expect(got).To(gomega.Equal(good))
	})

	ginkgo.It("returns empty when no candidate exists or parses", func() {
		cabundle.CandidatePaths = []string{
			filepath.Join(dir, "missing.pem"),
			filepath.Join(dir, "missing2.pem"),
		}
		got := cabundle.Resolve(func(string) string { return "" })
		gomega.Expect(got).To(gomega.BeEmpty())
	})
})

// TestCabundle is the ginkgo entry point.
func TestCabundle(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "CA Bundle Suite")
}
