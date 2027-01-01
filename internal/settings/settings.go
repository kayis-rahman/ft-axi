// Package settings reads the file that holds what differs from one owner's Mac
// to another's: browser profiles, drive names, timer schedules, the chat model,
// the apps whose store status is read and the guard's optional rules. The
// program carries no values of its own for any of them. docs/settings.md
// describes the file.
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Settings is the whole file. A section that is absent is nil.
type Settings struct {
	Browser *Browser `json:"browser,omitempty"`
	Cache   *Cache   `json:"cache,omitempty"`
	Nightly *Nightly `json:"nightly,omitempty"`
	Testlab *Testlab `json:"testlab,omitempty"`
	Chat    *Chat    `json:"chat,omitempty"`
	Stores  *Stores  `json:"stores,omitempty"`
	CI      *CI      `json:"ci,omitempty"`
	// ColabTest is who may send test runs to Colab and within what spend.
	ColabTest *ColabTest `json:"colab_test,omitempty"`
	Codespace *Codespace `json:"codespace,omitempty"`
	// Cloud is where coding may be sent to Claude Code cloud sessions.
	Cloud *Cloud `json:"cloud,omitempty"`
	// Backup is the daily copy of an app's record to another drive.
	Backup *Backup `json:"backup,omitempty"`
	// Privacy is the apps whose privacy text a site republishes.
	Privacy *Privacy `json:"privacy,omitempty"`
	Guard   Guard    `json:"guard"`
}

// Browser lists the kept Brave profiles.
type Browser struct {
	// CacheDir is a folder on a drive that may be unmounted, where profiles
	// keep their caches. "" leaves each cache inside its profile.
	CacheDir string             `json:"cache_dir,omitempty"`
	Profiles map[string]Profile `json:"profiles"`
}

// Profile is one kept sign-in profile.
type Profile struct {
	Port int `json:"port"`
	// Label, Colour (#RRGGBB) and ColourName set how the window presents
	// itself; with no Label the profile is left as it is.
	Label      string `json:"label,omitempty"`
	Colour     string `json:"colour,omitempty"`
	ColourName string `json:"colour_name,omitempty"`
}

// RGB is Colour as 0xRRGGBB.
func (p Profile) RGB() (uint32, error) {
	hex, ok := strings.CutPrefix(p.Colour, "#")
	n, err := strconv.ParseUint(hex, 16, 32)
	if !ok || len(hex) != 6 || err != nil {
		return 0, fmt.Errorf("colour %q is not #RRGGBB", p.Colour)
	}
	return uint32(n), nil
}

// Cache names the extra drives that hold shared caches. An empty section means
// the standard per-user folders.
type Cache struct {
	// WorkDrive holds cache/, offload/, tmp/ and Xcode/ folders.
	WorkDrive string `json:"work_drive,omitempty"`
	// ToolsDrive holds offload/ and BuildCache/home/ folders.
	ToolsDrive string `json:"tools_drive,omitempty"`
	// BuildUnusedHours, above zero, deletes a task's folder under a drive's
	// BuildCache when the task finishes or the folder rests this long.
	BuildUnusedHours int `json:"build_unused_hours,omitempty"`
	// TempDays, above zero, deletes what rests this long in the work drive's
	// tmp folder.
	TempDays int `json:"temp_days,omitempty"`
	// FreeFloorGB, above zero, deletes the oldest build folders and caches
	// early when a drive has less free.
	// A computer that names no drive has it apply to its internal disk.
	FreeFloorGB int `json:"free_floor_gb,omitempty"`
	// ClaudeHistoryDays, above zero, deletes Claude conversations under
	// ~/.claude/projects that have rested this long.
	ClaudeHistoryDays int `json:"claude_history_days,omitempty"`
	// TaskTempWarnGB, above zero, warns when one task's temporary folder holds
	// more. It deletes nothing.
	TaskTempWarnGB int `json:"task_temp_warn_gb,omitempty"`
}

// Nightly is the workflows to start each night.
type Nightly struct {
	GitHubOwner string `json:"github_owner"`
	TimeZone    string `json:"time_zone"`
	// Jobs is in start order.
	Jobs []Job `json:"jobs"`
}

// Job is one workflow to start each night.
type Job struct {
	Repo     string `json:"repo"`
	Workflow string `json:"workflow"`
	// After names the workflow of the same repo to let finish first.
	After string `json:"after,omitempty"`
}

// Testlab is the daily Test Lab rotation.
type Testlab struct {
	GitHubOwner string `json:"github_owner"`
	// Rotation names the repo whose turn each weekday is, keyed "sunday" to
	// "saturday".
	Rotation map[string]string `json:"rotation"`
}

// Chat is the model `colab chat` serves.
type Chat struct {
	// Model is the name the local API lists.
	Model string `json:"model"`
	// Builds are the model files to serve, by the GPU's memory.
	Builds []Build `json:"builds"`
	// ServerArgs are extra llama-server arguments.
	ServerArgs []string `json:"server_args,omitempty"`
	// LoadedMiB is graphics memory the smallest build fills; less means the
	// model is not on the GPU.
	LoadedMiB int `json:"loaded_mib"`
	// APIOwner owns the runtimes of a server `colab up` starts.
	APIOwner string `json:"api_owner,omitempty"`
}

// ColabTest is what `colab test` may send to Colab and spend there.
type ColabTest struct {
	// FirstAccount, "1" or "2", is asked first for a runtime.
	FirstAccount string `json:"first_account"`
	// MonthlyUnits caps what test runtimes cost in a calendar month.
	MonthlyUnits float64 `json:"monthly_units"`
	// Account2Floor is the balance tests leave on the second account.
	Account2Floor float64 `json:"account2_floor"`
	// Repos are the only repositories whose files may be sent.
	Repos []ColabRepo `json:"repos"`
}

// ColabRepo is one repository and what its tests need on a Linux runtime.
type ColabRepo struct {
	// Repo is owner/name on GitHub.
	Repo string `json:"repo"`
	// Apt names Ubuntu packages to install.
	Apt   []string    `json:"apt,omitempty"`
	Tools []ColabTool `json:"tools,omitempty"`
	// Env is set before the tests; a value may name $TOOLS and $PATH.
	Env map[string]string `json:"env,omitempty"`
}

// ColabTool is an archive unpacked into $TOOLS/name once per runtime, after its
// checksum, one of SHA256 and SHA512, is checked.
type ColabTool struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256,omitempty"`
	SHA512 string `json:"sha512,omitempty"`
}

var (
	reRepo     = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)
	reToolName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	reEnvName  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	reSHA256   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reSHA512   = regexp.MustCompile(`^[0-9a-f]{128}$`)
)

// LoadColabTest returns the colab_test section.
func LoadColabTest() (*ColabTest, error) {
	s, err := Load()
	if err != nil {
		return nil, err
	}
	c := s.ColabTest
	if c == nil {
		return nil, missing("colab_test")
	}
	if c.FirstAccount != "1" && c.FirstAccount != "2" {
		return nil, errors.New(`colab_test needs first_account "1" or "2"`)
	}
	if c.MonthlyUnits <= 0 || c.Account2Floor < 0 || len(c.Repos) == 0 {
		return nil, errors.New("colab_test needs monthly_units, account2_floor and repos")
	}
	for _, r := range c.Repos {
		if !reRepo.MatchString(r.Repo) {
			return nil, fmt.Errorf("colab_test repo %q is not owner/name", r.Repo)
		}
		for _, t := range r.Tools {
			// Exactly one checksum: an unchecked download would run on the runtime.
			one := t.SHA256 == "" && reSHA512.MatchString(t.SHA512) || t.SHA512 == "" && reSHA256.MatchString(t.SHA256)
			if !reToolName.MatchString(t.Name) || !strings.HasPrefix(t.URL, "https://") || !one {
				return nil, fmt.Errorf("colab_test %s: each tool needs a name, an https url and one of sha256 or sha512", r.Repo)
			}
		}
		for name := range r.Env {
			if !reEnvName.MatchString(name) {
				return nil, fmt.Errorf("colab_test %s: %q is not an environment variable name", r.Repo, name)
			}
		}
	}
	return c, nil
}

// Build serves a GPU with at least MinGPUMiB of memory.
type Build struct {
	MinGPUMiB int `json:"min_gpu_mib"`
	Context   int `json:"context"`
	// Files are the model's download addresses, a split model's first part first.
	Files []string `json:"files"`
}

// Stores names the apps `outside stores` reads.
type Stores struct {
	// Apps is in the order they are listed.
	Apps []App `json:"apps"`
	// TimeZone is whose 7:00 the daily store read is due at.
	TimeZone string `json:"time_zone,omitempty"`
	// PlayKeyFile is a Google service account key, a whole path or one under
	// "~/". Without it Google Play is read from its public page only.
	PlayKeyFile string `json:"play_key_file,omitempty"`
	// PlayReportsBucket is the Cloud Storage bucket of the developer account's
	// reports, which the reviews are read from.
	PlayReportsBucket string `json:"play_reports_bucket,omitempty"`
	// OurTesters are TestFlight testers' addresses counted as ours beside the
	// internal testers.
	OurTesters []string `json:"our_testers,omitempty"`
}

// App is one app and where it is listed. A store it is not on is left out.
type App struct {
	Name string `json:"name"`
	// AppStoreID is the app's number in App Store Connect.
	AppStoreID  string `json:"app_store_id,omitempty"`
	PlayPackage string `json:"play_package,omitempty"`
	// ItchURL is the game page's whole address.
	ItchURL string `json:"itch_url,omitempty"`
	// TapTapID is the number in the game's taptap.io address.
	TapTapID string `json:"taptap_id,omitempty"`
}

// CI names the repositories whose checks `ci` reads and the free plans it counts.
type CI struct {
	GitHubOwner string   `json:"github_owner"`
	Repos       []string `json:"repos"`
	// GitHubMinutes is the plan's included Actions minutes a calendar month,
	// in Linux minutes. 0 leaves GitHub's quota out.
	GitHubMinutes int       `json:"github_minutes,omitempty"`
	CircleCI      *CircleCI `json:"circleci,omitempty"`
	// OtherRunners are labels of self-hosted runners that are not the pool, so
	// `ci audit` asks no size label of their jobs.
	OtherRunners []string `json:"other_runners,omitempty"`
	// ToolCache is the folder of kept toolchains the pool clones into each job, a
	// whole path or one under "~/". `ci audit` reports no setup-go or setup-node
	// step whose version it holds.
	ToolCache string `json:"tool_cache,omitempty"`
}

// CircleCI is the CircleCI plan whose credits are counted.
type CircleCI struct {
	OrgID   string `json:"org_id"`
	Credits int    `json:"credits"`
	// ResetDay is the day of the month, UTC, the credits renew on.
	ResetDay int `json:"reset_day"`
}

// Cloud names the repositories `cloud` may start sessions for. A session there
// sees the history and can push to any branch GitHub does not protect.
type Cloud struct {
	// Repos are owner/name on GitHub, each connected to Claude by its owner.
	Repos []string `json:"repos"`
	// Model is the model sessions use; "" leaves it to Claude Code.
	Model string `json:"model,omitempty"`
	// MaxSessions is how many may be open at once; 0 means 2.
	MaxSessions int `json:"max_sessions,omitempty"`
	// KeepPercent of the weekly allowance is left to other work; 0 means 20.
	KeepPercent int `json:"keep_percent,omitempty"`
}

// Sessions is MaxSessions or its default.
func (c Cloud) Sessions() int {
	if c.MaxSessions == 0 {
		return 2
	}
	return c.MaxSessions
}

// Keep is KeepPercent or its default.
func (c Cloud) Keep() int {
	if c.KeepPercent == 0 {
		return 20
	}
	return c.KeepPercent
}

// LoadCloud returns the cloud section.
func LoadCloud() (*Cloud, error) {
	s, err := Load()
	if err != nil {
		return nil, err
	}
	c := s.Cloud
	if c == nil || len(c.Repos) == 0 {
		return nil, missing("cloud")
	}
	if c.MaxSessions < 0 || c.KeepPercent < 0 || c.KeepPercent > 99 {
		return nil, errors.New("cloud max_sessions cannot be negative and keep_percent is 0 to 99")
	}
	for _, r := range c.Repos {
		if !reRepo.MatchString(r) {
			return nil, fmt.Errorf("cloud repo %q is not owner/name", r)
		}
	}
	return c, nil
}

// Backup is where the app's record is, the drive that takes its daily copy and
// when.
type Backup struct {
	// Source is the app's data folder, a whole path or one under "~/".
	Source string `json:"source"`
	// Drive is the mount point of the drive that takes the copies, and Folder
	// where they go within it.
	Drive  string `json:"drive"`
	Folder string `json:"folder"`
	// KeepDays is how many days' copies are kept.
	KeepDays int `json:"keep_days"`
	// Hour and TimeZone are the clock hour the day's copy is due at.
	Hour     *int   `json:"hour"`
	TimeZone string `json:"time_zone"`
}

// LoadBackup returns the backup section, its source expanded.
func LoadBackup() (*Backup, error) {
	s, err := Load()
	if err != nil {
		return nil, err
	}
	b := s.Backup
	if b == nil {
		return nil, missing("backup")
	}
	if rest, ok := strings.CutPrefix(b.Source, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		b.Source = filepath.Join(home, rest)
	}
	// A folder outside the drive would be a copy on whatever disk it names.
	if !filepath.IsAbs(b.Source) || !filepath.IsAbs(b.Drive) || !filepath.IsLocal(b.Folder) {
		return nil, errors.New("backup needs source, drive (a whole path) and folder (within the drive)")
	}
	if b.KeepDays < 1 || b.Hour == nil || *b.Hour < 0 || *b.Hour > 23 {
		return nil, errors.New("backup needs keep_days of 1 or more and hour from 0 to 23")
	}
	// "" would load as UTC.
	if _, err := time.LoadLocation(b.TimeZone); err != nil || b.TimeZone == "" {
		return nil, fmt.Errorf("backup time_zone %q is not a zone such as Europe/London", b.TimeZone)
	}
	return b, nil
}

// Privacy names the site that republishes each app's privacy text, the apps,
// and the release kit that checks the live pages.
type Privacy struct {
	GitHubOwner string      `json:"github_owner"`
	Site        PrivacySite `json:"site"`
	// Check is the repository and folder of the program whose "privacy live"
	// action checks a live page.
	Check PrivacyCheck `json:"check"`
	// CommitName and CommitEmail sign the job's commits on the site.
	CommitName  string       `json:"commit_name"`
	CommitEmail string       `json:"commit_email"`
	Apps        []PrivacyApp `json:"apps"`
}

// PrivacySite is the site's repository and where things are in it.
type PrivacySite struct {
	Repo string `json:"repo"`
	// Sources records the blob of each text the site holds.
	Sources string `json:"sources"`
	// Sync is the folder of the tool that copies an app's text into the site.
	Sync string `json:"sync"`
}

// PrivacyCheck is where the live check's program is.
type PrivacyCheck struct {
	Repo string `json:"repo"`
	Dir  string `json:"dir"`
}

// PrivacyApp is one app: Page is its page name on the site, Name what notices
// call it.
type PrivacyApp struct {
	Name string `json:"name"`
	Page string `json:"page"`
	Repo string `json:"repo"`
}

var reName = regexp.MustCompile(`^[A-Za-z0-9_][\w.-]*$`)

// LoadPrivacy returns the privacy section.
func LoadPrivacy() (*Privacy, error) {
	s, err := Load()
	if err != nil {
		return nil, err
	}
	p := s.Privacy
	if p == nil || len(p.Apps) == 0 {
		return nil, missing("privacy")
	}
	// The names go into request paths, folder names and command lines.
	names := []string{p.GitHubOwner, p.Site.Repo, p.Check.Repo}
	for _, a := range p.Apps {
		if a.Name == "" {
			return nil, errors.New("every privacy app needs a name, a page and a repo")
		}
		names = append(names, a.Page, a.Repo)
	}
	for _, n := range names {
		if !reName.MatchString(n) {
			return nil, fmt.Errorf("privacy: %q is not a name; github_owner, the repos and each app's page are needed", n)
		}
	}
	if !filepath.IsLocal(p.Site.Sources) || !filepath.IsLocal(p.Site.Sync) || !filepath.IsLocal(p.Check.Dir) {
		return nil, errors.New("privacy needs site sources, site sync and check dir, each a path within its repository")
	}
	if p.CommitName == "" || p.CommitEmail == "" {
		return nil, errors.New("privacy needs commit_name and commit_email")
	}
	return p, nil
}

// Guard holds the guard's optional rules.
type Guard struct {
	RefusePython bool `json:"refuse_python,omitempty"`
	// PrivateNames, where set, is the check a push to a public repository
	// passes first.
	PrivateNames *PrivateNames `json:"private_names,omitempty"`
}

// PrivateNames names the list of words that must not reach a public repository,
// and those repositories. The list itself stays out of this file, so that
// whoever keeps it can change it on its own.
type PrivateNames struct {
	// List is a text file, one name a line; a path may start with ~/.
	List string `json:"list"`
	// Repos are owner/name on GitHub.
	Repos []string `json:"repos"`
}

// Valid reports what a private_names section lacks.
func (p PrivateNames) Valid() error {
	if p.List == "" || len(p.Repos) == 0 {
		return errors.New("guard private_names needs list and repos")
	}
	for _, r := range p.Repos {
		if !reRepo.MatchString(r) {
			return fmt.Errorf("guard private_names repo %q is not owner/name", r)
		}
	}
	return nil
}

// Path is where the settings file lives.
func Path() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "ft-axi", "settings.json"), nil
}

// Parse reads a settings file's content. An unknown key is an error: a misspelt
// one would otherwise turn a timer or a rule off in silence.
func Parse(data []byte) (Settings, error) {
	var s Settings
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return Settings{}, err
	}
	return s, nil
}

// Load reads this Mac's settings file. A missing file is an error that wraps
// fs.ErrNotExist.
func Load() (Settings, error) {
	path, err := Path()
	if err != nil {
		return Settings{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Settings{}, fmt.Errorf("no settings file at %s (docs/settings.md): %w", path, fs.ErrNotExist)
	}
	if err != nil {
		return Settings{}, err
	}
	s, err := Parse(data)
	if err != nil {
		return Settings{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func missing(section string) error {
	path, _ := Path()
	return fmt.Errorf("no %q section in %s (docs/settings.md)", section, path)
}

// LoadBrowser returns the browser section.
func LoadBrowser() (*Browser, error) {
	s, err := Load()
	if err != nil {
		return nil, err
	}
	if s.Browser == nil || len(s.Browser.Profiles) == 0 {
		return nil, missing("browser")
	}
	// Two profiles sharing a port would attach to each other's Brave, and two
	// sharing a label or colour could not be told apart on screen.
	ports, labels, colours := map[int]bool{}, map[string]bool{}, map[uint32]bool{}
	for name, p := range s.Browser.Profiles {
		if p.Port < 1 || p.Port > 65535 {
			return nil, fmt.Errorf("browser profile %q needs a port", name)
		}
		if ports[p.Port] {
			return nil, fmt.Errorf("browser profile %q repeats another's port %d", name, p.Port)
		}
		ports[p.Port] = true
		if p.Label == "" {
			continue
		}
		colour, err := p.RGB()
		if err != nil {
			return nil, fmt.Errorf("browser profile %q: %w", name, err)
		}
		if labels[p.Label] || colours[colour] {
			return nil, fmt.Errorf("browser profile %q repeats another's label or colour", name)
		}
		labels[p.Label], colours[colour] = true, true
	}
	return s.Browser, nil
}

// LoadCache returns the cache section.
func LoadCache() (*Cache, error) {
	s, err := Load()
	if err != nil {
		return nil, err
	}
	if s.Cache == nil {
		return nil, missing("cache")
	}
	if c := s.Cache; c.BuildUnusedHours < 0 || c.TempDays < 0 || c.FreeFloorGB < 0 || c.ClaudeHistoryDays < 0 || c.TaskTempWarnGB < 0 {
		return nil, errors.New("cache build_unused_hours, temp_days, free_floor_gb, claude_history_days and task_temp_warn_gb cannot be negative")
	}
	return s.Cache, nil
}

// LoadNightly returns the nightly section.
func LoadNightly() (*Nightly, error) {
	s, err := Load()
	if err != nil {
		return nil, err
	}
	n := s.Nightly
	if n == nil || len(n.Jobs) == 0 {
		return nil, missing("nightly")
	}
	if n.GitHubOwner == "" {
		return nil, errors.New("nightly needs github_owner")
	}
	// "" would load as UTC.
	if _, err := time.LoadLocation(n.TimeZone); err != nil || n.TimeZone == "" {
		return nil, fmt.Errorf("nightly time_zone %q is not a zone such as Europe/London", n.TimeZone)
	}
	for _, j := range n.Jobs {
		if j.Repo == "" || j.Workflow == "" {
			return nil, errors.New("every nightly job needs a repo and a workflow")
		}
	}
	return n, nil
}

// Weekdays are the rotation's keys, Sunday first.
var Weekdays = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}

// LoadTestlab returns the testlab section.
func LoadTestlab() (*Testlab, error) {
	s, err := Load()
	if err != nil {
		return nil, err
	}
	t := s.Testlab
	if t == nil {
		return nil, missing("testlab")
	}
	if t.GitHubOwner == "" {
		return nil, errors.New("testlab needs github_owner")
	}
	for _, day := range Weekdays {
		if t.Rotation[day] == "" {
			return nil, fmt.Errorf("testlab rotation names no repo for %s", day)
		}
	}
	for day := range t.Rotation {
		if !slices.Contains(Weekdays, day) {
			return nil, fmt.Errorf("testlab rotation has %q, which is not a weekday", day)
		}
	}
	return t, nil
}

// LoadStores returns the stores section.
func LoadStores() (*Stores, error) {
	s, err := Load()
	if err != nil {
		return nil, err
	}
	if s.Stores == nil || len(s.Stores.Apps) == 0 {
		return nil, missing("stores")
	}
	for _, a := range s.Stores.Apps {
		if a.Name == "" || a == (App{Name: a.Name}) {
			return nil, errors.New("every stores app needs a name and at least one store")
		}
	}
	return s.Stores, nil
}

// LoadChat returns the chat section.
func LoadChat() (*Chat, error) {
	s, err := Load()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no chat model is set: %w", err)
	}
	if err != nil {
		return nil, err
	}
	c := s.Chat
	if c == nil {
		return nil, fmt.Errorf("no chat model is set: %w", missing("chat"))
	}
	if c.Model == "" || c.LoadedMiB < 1 || len(c.Builds) == 0 {
		return nil, errors.New("chat needs model, loaded_mib and builds")
	}
	smallest := c.Builds[0].MinGPUMiB
	for _, b := range c.Builds {
		if b.Context < 1 || len(b.Files) == 0 {
			return nil, errors.New("every chat build needs a context and files")
		}
		smallest = min(smallest, b.MinGPUMiB)
	}
	// Without one, a small GPU would be rented and then have nothing to serve.
	if smallest != 0 {
		return nil, errors.New("one chat build needs min_gpu_mib 0")
	}
	return c, nil
}

// Codespace is the one repository `codespace` keeps a codespace of.
type Codespace struct {
	Repo string `json:"repo"`
	// BudgetChecked is the day, as 2006-01-02, the account's $0 Codespaces
	// budget that stops usage was seen. GitHub has no way to ask a personal
	// account's budget, so create needs someone to have looked.
	BudgetChecked string `json:"budget_checked,omitempty"`
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// LoadCodespace returns the codespace section.
func LoadCodespace() (*Codespace, error) {
	s, err := Load()
	if err != nil {
		return nil, err
	}
	c := s.Codespace
	if c == nil {
		return nil, missing("codespace")
	}
	// The name goes into request paths.
	if !repoName.MatchString(c.Repo) {
		return nil, fmt.Errorf("codespace repo %q is not owner/name", c.Repo)
	}
	if c.BudgetChecked != "" {
		if _, err := time.Parse(time.DateOnly, c.BudgetChecked); err != nil {
			return nil, fmt.Errorf("codespace budget_checked %q is not a day such as 2006-01-02", c.BudgetChecked)
		}
	}
	return c, nil
}

// LoadCI returns the ci section.
func LoadCI() (*CI, error) {
	s, err := Load()
	if err != nil {
		return nil, err
	}
	c := s.CI
	if c == nil || len(c.Repos) == 0 {
		return nil, missing("ci")
	}
	if c.GitHubOwner == "" {
		return nil, errors.New("ci needs github_owner")
	}
	if slices.Contains(c.Repos, "") || c.GitHubMinutes < 0 {
		return nil, errors.New("ci repos are names, and github_minutes is not negative")
	}
	// A day past the 28th is not in every month.
	if p := c.CircleCI; p != nil && (p.OrgID == "" || p.Credits < 1 || p.ResetDay < 1 || p.ResetDay > 28) {
		return nil, errors.New("ci circleci needs org_id, credits and a reset_day from 1 to 28")
	}
	return c, nil
}
