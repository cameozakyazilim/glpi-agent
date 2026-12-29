#!/usr/bin/perl

use strict;
use warnings;

use Digest::SHA qw(sha256_hex);
use File::Temp qw(tempdir);
use File::Spec;
use Test::More;

use GLPI::Agent::Updater;

# Version comparison tests
ok( GLPI::Agent::Updater::isNewer('v1.23.1',   '1.23.0'),   'v1.23.1 > 1.23.0');
ok( GLPI::Agent::Updater::isNewer('v1.23.0.1', '1.23.0'),   'v1.23.0.1 > 1.23.0');
ok( GLPI::Agent::Updater::isNewer('1.23.0.2',  '1.23.0.1'), '1.23.0.2 > 1.23.0.1');
ok( GLPI::Agent::Updater::isNewer('1.23',      '1.23-dev'), '1.23 > 1.23-dev');
ok( GLPI::Agent::Updater::isNewer('1.23-beta2','1.23-beta1'), '1.23-beta2 > 1.23-beta1');
ok(!GLPI::Agent::Updater::isNewer('1.23.0',    '1.23.0'),   '1.23.0 == 1.23.0');
ok(!GLPI::Agent::Updater::isNewer('1.23.0.1',  'v1.23.0.1'),'1.23.0.1 == v1.23.0.1');
ok(!GLPI::Agent::Updater::isNewer('1.23.0',    '1.23.0.1'), '1.23.0 < 1.23.0.1');
ok(!GLPI::Agent::Updater::isNewer('1.22.9',    '1.23.0'),   '1.22.9 < 1.23.0');

# Asset selection tests
my $release = {
    tag_name => 'v1.23.1',
    assets   => [
        { name => 'GLPI-Agent-1.23.1-x64.zip' },
        { name => 'GLPI-Agent-1.23.1-x86.msi' },
        { name => 'GLPI-Agent-1.23.1-x64.msi' },
        { name => 'glpi-agent-1.23.1.sha256' },
    ],
};

my $msi_x64 = GLPI::Agent::Updater::selectMSIAsset($release, 'x64');
is($msi_x64->{name}, 'GLPI-Agent-1.23.1-x64.msi', 'selected x64 MSI asset');

my $msi_x86 = GLPI::Agent::Updater::selectMSIAsset($release, 'x86');
is($msi_x86->{name}, 'GLPI-Agent-1.23.1-x86.msi', 'selected x86 MSI asset');

my $sha_asset = GLPI::Agent::Updater::selectSHA256Asset($release, $msi_x64->{name});
is($sha_asset->{name}, 'glpi-agent-1.23.1.sha256', 'selected sha256 asset');

# SHA-256 verification tests
my $dir = tempdir(CLEANUP => 1);
my $msi_file = File::Spec->catfile($dir, 'GLPI-Agent-1.23.1-x64.msi');
my $sha_file = File::Spec->catfile($dir, 'glpi-agent-1.23.1.sha256');
my $payload  = 'fake-msi-content-for-glpi-agent-updater-test';

open my $mfh, '>:raw', $msi_file or die $!;
print $mfh $payload;
close $mfh;

my $good_hash = sha256_hex($payload);
open my $sfh, '>', $sha_file or die $!;
print $sfh "$good_hash  GLPI-Agent-1.23.1-x64.msi\n";
close $sfh;

is(GLPI::Agent::Updater::verifySHA256($msi_file, $sha_file, 'GLPI-Agent-1.23.1-x64.msi'), undef, 'valid SHA-256 passes');

open my $bfh, '>', $sha_file or die $!;
print $bfh ("0" x 64) . "  GLPI-Agent-1.23.1-x64.msi\n";
close $bfh;

like(GLPI::Agent::Updater::verifySHA256($msi_file, $sha_file, 'GLPI-Agent-1.23.1-x64.msi'), qr/SHA-256 mismatch/, 'invalid SHA-256 fails');

done_testing();
