# Homebrew formula for Aether, built from source, so macOS has no unsigned
# download to question. Until a version is tagged it builds main:
#
#   brew tap mranandkumarsharma/aether https://github.com/mranandkumarsharma/aether
#   brew install --HEAD mranandkumarsharma/aether/aether
class Aether < Formula
  desc "Local runtime for AI agents: runs, approvals and workflows on your Mac"
  homepage "https://github.com/mranandkumarsharma/aether"
  license "MIT"
  head "https://github.com/mranandkumarsharma/aether.git", branch: "main"

  depends_on "go" => :build
  depends_on :macos

  def install
    ldflags = "-s -w -X aether/internal/config.Stamp=#{version}"
    system "go", "build", *std_go_args(ldflags:, output: bin/"aether"), "./cmd/aether"
    system "go", "build", *std_go_args(ldflags:, output: bin/"aetherd"), "./cmd/aetherd"
  end

  def caveats
    <<~EOS
      Add a model key to the Keychain (a Groq key starts gsk_):
        security add-generic-password -a "$USER" -s aether-groq -w
      Keep Aether running in the background, started at login:
        aether service install
      Then open the web page:
        aether ui -admin
      After an upgrade, run aether service install again to restart it.
    EOS
  end

  test do
    assert_match "aether #{version}", shell_output("#{bin}/aether version")
    assert_match "aetherd #{version}", shell_output("#{bin}/aetherd -version")
    # A first start with an empty data folder: the doctor finds it private
    # and running, with the stand-in test models ready and no key needed.
    ENV["AETHER_HOME"] = testpath/"data"
    ENV["AETHER_ADDR"] = "127.0.0.1:#{free_port}"
    ENV["AETHER_TEST_MODELS"] = "1"
    pid = spawn bin/"aetherd"
    begin
      sleep 3
      assert_match "Aether is running", shell_output("#{bin}/aether doctor 2>&1")
    ensure
      Process.kill("TERM", pid)
      Process.wait(pid)
    end
  end
end
