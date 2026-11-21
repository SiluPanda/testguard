class Testguard < Formula
  desc "Zero-LLM git-diff AST integrity gate catching coding agents tampering with tests"
  homepage "https://github.com/SiluPanda/testguard"
  version "0.1.0"
  license "MIT"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/SiluPanda/testguard/releases/download/v0.1.0/testguard_v0.1.0_darwin_arm64.tar.gz"
      sha256 "6403bf52b4d9c706d100715b605782dd14899dc6ad38774134f1142862c241a5"
    else
      url "https://github.com/SiluPanda/testguard/releases/download/v0.1.0/testguard_v0.1.0_darwin_amd64.tar.gz"
      sha256 "d35e1c56887313e2361958f3a8f8a16f22066c79ec8386836f96b6497a652e9d"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/SiluPanda/testguard/releases/download/v0.1.0/testguard_v0.1.0_linux_arm64.tar.gz"
      sha256 "b000e12d6db8b7a683f79ccd5f7cf5f85b06e6dd8c4bd92bd713bf4727537f14"
    else
      url "https://github.com/SiluPanda/testguard/releases/download/v0.1.0/testguard_v0.1.0_linux_amd64.tar.gz"
      sha256 "74c21f225143a3cb8aeeda26fd2c12dd174ae8022fc46ebbbf5f3ef6025c968f"
    end
  end

  def install
    bin.install "testguard"
  end

  test do
    assert_match "testguard #{version}", shell_output("#{bin}/testguard version")
  end
end
