package GLPI::Agent::Updater;

use strict;
use warnings;

use English qw(-no_match_vars);
use File::Basename qw(basename dirname);
use File::Path qw(make_path);
use File::Spec;

use GLPI::Agent::Version;

use constant {
    DEFAULT_REPO             => 'cameozakyazilim/glpi-agent',
    DEFAULT_INTERVAL         => 300, # 5 minutes
    MIN_INTERVAL             => 60,
    STARTUP_DELAY            => 15,
    MAX_FAILURES_PER_TAG     => 3,
    FAILURE_COOLDOWN         => 3600,
    GITHUB_API_BASE          => 'https://api.github.com',
};

sub new {
    my ($class, %params) = @_;

    my $self = {
        logger        => $params{logger},
        config        => $params{config} || {},
        api_base      => $params{api_base} || GITHUB_API_BASE,
        _etag         => undef,
        _last_tag     => undef,
        _failed_tag   => undef,
        _fail_count   => 0,
        _last_fail_at => 0,
        _stop         => 0,
    };

    bless $self, $class;

    return $self;
}

sub stop {
    my ($self) = @_;
    $self->{_stop} = 1;
}

sub _log {
    my ($self, $level, $msg) = @_;
    return unless $self->{logger};
    $self->{logger}->$level("[auto-updater] $msg");
}

sub loadSettings {
    my ($self) = @_;

    my %settings = (
        enabled           => 1,
        repository        => DEFAULT_REPO,
        interval          => DEFAULT_INTERVAL,
        include_prerelease => 0,
        github_token      => '',
        install_dir       => '',
        version           => $GLPI::Agent::Version::VERSION,
        proxy             => $self->{config}->{proxy} || '',
        no_ssl_check      => $self->{config}->{'no-ssl-check'} ? 1 : 0,
        vardir            => $self->{config}->{vardir} || '',
    );

    if ($OSNAME eq 'MSWin32') {
        eval {
            require Win32::TieRegistry;
            Win32::TieRegistry->import(
                Delimiter   => '/',
                ArrayValues => 0,
            );
            my $provider = $GLPI::Agent::Version::PROVIDER || 'GLPI';
            my $base_key = "LMachine/SOFTWARE/$provider-Agent";

            my $inst = $Win32::TieRegistry::Registry->{"$base_key/Installer"};
            if ($inst) {
                $settings{version}     = $inst->{'/Version'}    if defined $inst->{'/Version'} && length $inst->{'/Version'};
                $settings{install_dir} = $inst->{'/InstallDir'} if defined $inst->{'/InstallDir'} && length $inst->{'/InstallDir'};
            }

            my $upd = $Win32::TieRegistry::Registry->{"$base_key/Updater"};
            if ($upd) {
                if (defined $upd->{'/Enabled'} && length $upd->{'/Enabled'}) {
                    $settings{enabled} = _parse_bool($upd->{'/Enabled'}, 1);
                }
                if (defined $upd->{'/Repository'} && length $upd->{'/Repository'}) {
                    $settings{repository} = _trim($upd->{'/Repository'});
                }
                if (defined $upd->{'/Interval'} && $upd->{'/Interval'} =~ /^\s*(\d+)\s*$/) {
                    $settings{interval} = int($1);
                }
                if (defined $upd->{'/IncludePrerelease'} && length $upd->{'/IncludePrerelease'}) {
                    $settings{include_prerelease} = _parse_bool($upd->{'/IncludePrerelease'}, 0);
                }
                if (defined $upd->{'/GitHubToken'} && length $upd->{'/GitHubToken'}) {
                    $settings{github_token} = _trim($upd->{'/GitHubToken'});
                }
            }
        };
    }

    $settings{interval} = DEFAULT_INTERVAL if !$settings{interval} || $settings{interval} <= 0;
    $settings{interval} = MIN_INTERVAL     if $settings{interval} < MIN_INTERVAL;

    if (!$settings{vardir} && $settings{install_dir}) {
        $settings{vardir} = File::Spec->catdir($settings{install_dir}, 'var');
    }

    return \%settings;
}

sub _trim {
    my ($val) = @_;
    return '' unless defined $val;
    $val =~ s/^\s+|\s+$//g;
    return $val;
}

sub _parse_bool {
    my ($val, $default) = @_;
    return $default unless defined $val;
    my $lc = lc(_trim($val));
    return 1 if $lc eq '1' || $lc eq 'true' || $lc eq 'yes' || $lc eq 'on';
    return 0 if $lc eq '0' || $lc eq 'false' || $lc eq 'no' || $lc eq 'off';
    return $default;
}

sub parseVersion {
    my ($raw) = @_;
    return undef unless defined $raw;

    my $s = _trim($raw);
    $s =~ s/^[vV]//;
    return undef unless length $s;

    my $pre = '';
    if ($s =~ s/-(.*)$//) {
        $pre = $1;
        $pre =~ s/\+.*$//;
    }
    $s =~ s/\+.*$//;

    my @parts = split /\./, $s;
    return undef if @parts < 2 || @parts > 4;

    for my $p (@parts) {
        return undef unless $p =~ /^\d+$/;
    }

    return {
        raw        => $raw,
        major      => int($parts[0]),
        minor      => int($parts[1]),
        patch      => defined $parts[2] ? int($parts[2]) : 0,
        build      => defined $parts[3] ? int($parts[3]) : 0,
        prerelease => $pre,
    };
}

sub compareVersions {
    my ($a_str, $b_str) = @_;
    my $a = parseVersion($a_str);
    my $b = parseVersion($b_str);
    return undef unless $a && $b;

    for my $field (qw(major minor patch build)) {
        return -1 if $a->{$field} < $b->{$field};
        return  1 if $a->{$field} > $b->{$field};
    }

    # Stable release > prerelease of same numeric version
    return  0 if $a->{prerelease} eq '' && $b->{prerelease} eq '';
    return  1 if $a->{prerelease} eq '';
    return -1 if $b->{prerelease} eq '';

    return _compare_prerelease($a->{prerelease}, $b->{prerelease});
}

sub _compare_prerelease {
    my ($a, $b) = @_;
    return 0 if $a eq $b;

    my @pa = split /\./, $a;
    my @pb = split /\./, $b;
    my $max = @pa > @pb ? scalar(@pa) : scalar(@pb);

    for (my $i = 0; $i < $max; $i++) {
        return -1 if $i >= @pa;
        return  1 if $i >= @pb;
        next if $pa[$i] eq $pb[$i];

        if ($pa[$i] =~ /^\d+$/ && $pb[$i] =~ /^\d+$/) {
            return $pa[$i] <=> $pb[$i];
        }
        return $pa[$i] cmp $pb[$i];
    }

    return 0;
}

sub isNewer {
    my ($remote_tag, $current_ver) = @_;
    my $cmp = compareVersions($remote_tag, $current_ver);
    return 0 unless defined $cmp;
    return $cmp > 0 ? 1 : 0;
}

sub detectArch {
    return 'x64' if $OSNAME eq 'MSWin32' && ($ENV{PROCESSOR_ARCHITECTURE} || '') =~ /64/i;
    return 'x64' if $OSNAME eq 'MSWin32' && ($ENV{PROCESSOR_ARCHITEW6432} || '') =~ /64/i;
    require Config;
    return ($Config::Config{archname} || '') =~ /x64|amd64|64/i ? 'x64' : 'x86';
}

sub selectMSIAsset {
    my ($release, $arch) = @_;
    return undef unless $release && ref($release->{assets}) eq 'ARRAY';

    $arch ||= detectArch();
    my $arch_lc = lc($arch);
    my $fallback;

    for my $asset (@{$release->{assets}}) {
        my $name = $asset->{name} || '';
        my $name_lc = lc($name);
        next unless $name_lc =~ /\.msi$/;
        return $asset if index($name_lc, $arch_lc) != -1;
        $fallback = $asset if !$fallback && $name_lc !~ /x86|x64/;
    }

    return $fallback;
}

sub selectSHA256Asset {
    my ($release, $msi_name) = @_;
    return undef unless $release && ref($release->{assets}) eq 'ARRAY';

    my $msi_lc = lc($msi_name || '');
    my $generic;

    for my $asset (@{$release->{assets}}) {
        my $name_lc = lc($asset->{name} || '');
        return $asset if $name_lc eq "$msi_lc.sha256" || $name_lc eq "$msi_lc.sha256sum";
        $generic = $asset if !$generic && $name_lc =~ /\.sha256(?:sum)?$/;
    }

    return $generic;
}

sub _buildUserAgent {
    my ($self, $settings, $timeout) = @_;

    require LWP::UserAgent;
    my %ssl_opts = (verify_hostname => $settings->{no_ssl_check} ? 0 : 1);
    if (!$settings->{no_ssl_check}) {
        eval {
            require Mozilla::CA;
            $ssl_opts{SSL_ca_file} = Mozilla::CA::SSL_ca_file();
        };
    }

    my $ua = LWP::UserAgent->new(
        agent    => "GLPI-Agent/$GLPI::Agent::Version::VERSION (Windows Auto-Updater)",
        timeout  => $timeout || 60,
        ssl_opts => \%ssl_opts,
    );

    if ($settings->{proxy}) {
        $ua->proxy([qw(http https)], $settings->{proxy});
    } else {
        $ua->env_proxy();
    }

    return $ua;
}

sub _apiHeaders {
    my ($self, $settings, $accept) = @_;
    my @headers = (
        'Accept'               => $accept || 'application/vnd.github+json',
        'X-GitHub-Api-Version' => '2022-11-28',
    );
    if ($settings->{github_token}) {
        push @headers, 'Authorization' => 'Bearer ' . $settings->{github_token};
    }
    return @headers;
}

sub fetchLatestRelease {
    my ($self, $settings) = @_;

    my $repo = $settings->{repository} || DEFAULT_REPO;
    $repo =~ s{^/+|/+$}{}g;
    return (undef, "invalid repository '$repo'") unless $repo =~ m{^[^/]+/[^/]+$};

    my $url = $settings->{include_prerelease}
        ? "$self->{api_base}/repos/$repo/releases?per_page=10"
        : "$self->{api_base}/repos/$repo/releases/latest";

    my $ua = $self->_buildUserAgent($settings, 60);
    my @headers = $self->_apiHeaders($settings, 'application/vnd.github+json');
    push @headers, 'If-None-Match' => $self->{_etag} if defined $self->{_etag};

    my $resp = $ua->get($url, @headers);
    if ($resp->code == 304) {
        return ('NOT_MODIFIED', undef);
    }
    unless ($resp->is_success) {
        return (undef, "GitHub API HTTP " . $resp->status_line);
    }

    my $etag = $resp->header('ETag');
    $self->{_etag} = $etag if defined $etag && length $etag;

    require Cpanel::JSON::XS;
    my $data = eval { Cpanel::JSON::XS::decode_json($resp->decoded_content) };
    return (undef, "Failed to parse GitHub API JSON: $@") if $@ || !$data;

    if (!$settings->{include_prerelease}) {
        return (undef, "Latest release is a draft") if $data->{draft};
        return ($data, undef);
    }

    if (ref($data) eq 'ARRAY') {
        for my $rel (@$data) {
            return ($rel, undef) unless $rel->{draft};
        }
    }
    return (undef, "No published releases found for $repo");
}

sub downloadAsset {
    my ($self, $settings, $asset, $dest_path) = @_;

    my $url = ($settings->{github_token} && $asset->{url})
        ? $asset->{url}
        : $asset->{browser_download_url};
    return "Asset '$asset->{name}' has no download URL" unless $url;

    my $dir = dirname($dest_path);
    make_path($dir) unless -d $dir;

    my $part_path = "$dest_path.part";
    unlink $part_path if -e $part_path;

    my $ua = $self->_buildUserAgent($settings, 600);
    my @headers = $self->_apiHeaders($settings, 'application/octet-stream');

    my $resp = $ua->get($url, @headers, ':content_file' => $part_path);
    unless ($resp->is_success) {
        unlink $part_path if -e $part_path;
        return "Download failed for $asset->{name}: HTTP " . $resp->status_line;
    }

    if ($asset->{size} && -s $part_path != $asset->{size}) {
        my $got = -s $part_path || 0;
        unlink $part_path if -e $part_path;
        return "Incomplete download for $asset->{name}: got $got bytes, expected $asset->{size}";
    }

    unlink $dest_path if -e $dest_path;
    rename($part_path, $dest_path)
        or return "Failed to move $part_path to $dest_path: $OS_ERROR";

    return undef;
}

sub verifySHA256 {
    my ($file_path, $sha_file_path, $target_name) = @_;

    open my $fh, '<', $sha_file_path
        or return "Cannot open checksum file $sha_file_path: $OS_ERROR";

    my $target_lc = lc(basename($target_name));
    my ($expected, $single_hash, $valid_lines) = (undef, undef, 0);

    while (my $line = <$fh>) {
        $line =~ s/^\s+|\s+$//g;
        next if $line eq '' || $line =~ /^#/;
        my ($hash, $fname) = split /\s+/, $line, 2;
        next unless defined $hash && $hash =~ /^[0-9a-fA-F]{64}$/;
        $valid_lines++;
        $single_hash = lc($hash);
        if (defined $fname) {
            $fname =~ s/^\*//;
            if (lc(basename($fname)) eq $target_lc) {
                $expected = lc($hash);
                last;
            }
        }
    }
    close $fh;

    $expected = $single_hash if !defined($expected) && $valid_lines == 1;
    return "No SHA-256 entry found for '$target_name'" unless defined $expected;

    require Digest::SHA;
    my $sha = Digest::SHA->new(256);
    $sha->addfile($file_path, 'b');
    my $actual = lc($sha->hexdigest);

    return "SHA-256 mismatch for $target_name: expected $expected, got $actual"
        if $actual ne $expected;

    return undef;
}

sub launchMSIUpgrade {
    my ($self, $msi_path, $version, $work_dir) = @_;

    return "MSI upgrade is only supported on Windows" unless $OSNAME eq 'MSWin32';

    my $safe_ver = $version;
    $safe_ver =~ s/[^0-9A-Za-z._-]/_/g;
    my $log_path = File::Spec->catfile($work_dir, "msi-upgrade-$safe_ver-" . time() . ".log");

    $self->_log('info', "Launching detached MSI upgrade to $version (log: $log_path)");

    my $cmd = sprintf(
        'start /b "" cmd /S /C "ping -n 3 127.0.0.1 >nul & msiexec.exe /i "%s" /qn /norestart /L*v "%s" & del /F /Q "%s"" >nul',
        $msi_path, $log_path, $msi_path
    );

    system($cmd);
    return undef;
}

sub _recordFailure {
    my ($self, $tag) = @_;
    if (!defined $self->{_failed_tag} || $self->{_failed_tag} ne $tag) {
        $self->{_failed_tag} = $tag;
        $self->{_fail_count} = 1;
    } else {
        $self->{_fail_count}++;
    }
    $self->{_last_fail_at} = time();
}

sub checkOnce {
    my ($self, %opts) = @_;

    my $settings = $opts{settings} || $self->loadSettings();
    unless ($settings->{enabled}) {
        $self->_log('debug', "Auto-updater disabled in configuration");
        return 0;
    }

    my $current = $settings->{version} || $GLPI::Agent::Version::VERSION;
    my ($release, $err) = $self->fetchLatestRelease($settings);
    if ($err) {
        $self->_log('error', "Update check failed: $err");
        return 0;
    }

    if ($release eq 'NOT_MODIFIED') {
        $self->_log('debug', "No new release on $settings->{repository} (HTTP 304 Not Modified, current=$current)");
        return 0;
    }

    my $tag = $release->{tag_name} || '';
    $self->{_last_tag} = $tag;

    unless (isNewer($tag, $current)) {
        $self->_log('debug', "GLPI Agent is up to date (current=$current, latest=$tag)");
        return 0;
    }

    # Cooldown check if this tag repeatedly failed
    if (defined $self->{_failed_tag} && $self->{_failed_tag} eq $tag
        && $self->{_fail_count} >= MAX_FAILURES_PER_TAG)
    {
        if (time() - $self->{_last_fail_at} < FAILURE_COOLDOWN) {
            $self->_log('debug', "Skipping tag $tag (failed $self->{_fail_count} times; in cooldown)");
            return 0;
        }
        $self->{_fail_count} = 0;
    }

    my $arch = detectArch();
    my $msi_asset = selectMSIAsset($release, $arch);
    unless ($msi_asset) {
        $self->_log('error', "No matching .msi asset found for arch $arch in release $tag");
        $self->_recordFailure($tag);
        return 0;
    }

    my $work_dir = $settings->{vardir}
        ? File::Spec->catdir($settings->{vardir}, 'updater')
        : File::Spec->catdir(File::Spec->tmpdir(), 'glpi-agent-updater');

    make_path($work_dir) unless -d $work_dir;

    my $msi_dest = File::Spec->catfile($work_dir, $msi_asset->{name});
    $self->_log('info', "New version available: $current -> $tag ($msi_asset->{name}). Downloading...");

    if (my $dl_err = $self->downloadAsset($settings, $msi_asset, $msi_dest)) {
        $self->_log('error', $dl_err);
        $self->_recordFailure($tag);
        return 0;
    }

    # Verify SHA-256 checksum if a .sha256 asset is published on the release
    if (my $sha_asset = selectSHA256Asset($release, $msi_asset->{name})) {
        my $sha_dest = File::Spec->catfile($work_dir, $sha_asset->{name});
        if (my $sha_dl_err = $self->downloadAsset($settings, $sha_asset, $sha_dest)) {
            unlink $msi_dest;
            $self->_log('error', "Checksum download failed: $sha_dl_err");
            $self->_recordFailure($tag);
            return 0;
        }
        my $verify_err = verifySHA256($msi_dest, $sha_dest, $msi_asset->{name});
        unlink $sha_dest;
        if ($verify_err) {
            unlink $msi_dest;
            $self->_log('error', $verify_err);
            $self->_recordFailure($tag);
            return 0;
        }
        $self->_log('info', "SHA-256 checksum verified for $msi_asset->{name}");
    }

    if ($opts{dry_run}) {
        unlink $msi_dest;
        $self->_log('info', "Dry-run mode: skipping MSI installation of $tag");
        return 1;
    }

    if (my $inst_err = $self->launchMSIUpgrade($msi_dest, $tag, $work_dir)) {
        $self->_log('error', $inst_err);
        $self->_recordFailure($tag);
        return 0;
    }

    $self->{_failed_tag} = undef;
    $self->{_fail_count} = 0;
    return 1;
}

sub runLoop {
    my ($self) = @_;

    my $settings = $self->loadSettings();
    $self->_log('info', sprintf(
        "Embedded auto-updater started (repo=%s, interval=%ds, current=%s, enabled=%d)",
        $settings->{repository}, $settings->{interval}, $settings->{version}, $settings->{enabled}
    ));

    # Brief startup delay so networking is ready after boot
    for (1 .. STARTUP_DELAY) {
        return if $self->{_stop};
        sleep(1);
    }

    while (!$self->{_stop}) {
        $settings = $self->loadSettings();
        eval {
            $self->checkOnce(settings => $settings);
        };
        $self->_log('error', "Unexpected error during update check: $@") if $@;

        my $wait = $settings->{interval} || DEFAULT_INTERVAL;
        for (1 .. $wait) {
            return if $self->{_stop};
            sleep(1);
        }
    }

    $self->_log('info', "Embedded auto-updater stopped");
}

1;
