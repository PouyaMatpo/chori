import 'dart:io';

import 'package:chori_connect/models/models.dart';
import 'package:chori_connect/services/app_storage.dart';
import 'package:chori_connect/theme/app_theme.dart';
import 'package:chori_connect/widgets/glass.dart';
import 'package:chori_connect/widgets/routing_page.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('AppSettingsData defaults to single iran rule and Chocolate4U 24h auto-update', () {
    const settings = AppSettingsData();
    expect(settings.routing.domainStrategy, 'IPIfNonMatch');
    expect(settings.routing.finalAction, RoutingAction.proxy);
    expect(settings.routing.rules.length, 1);

    final iranRule = settings.routing.rules.first;
    expect(iranRule.name, 'iran');
    expect(iranRule.enabled, isTrue);
    expect(iranRule.action, RoutingAction.direct);
    expect(iranRule.domains, ['geosite:ir']);
    expect(iranRule.ips, ['geoip:ir']);

    expect(settings.geoDataConfig.providerId, 'chocolate4u');
    expect(settings.geoDataConfig.autoUpdateHours, 24);

    final roundTrip = AppStateData.fromJson(
      const AppStateData(settings: settings).toJson(),
    );
    expect(roundTrip.settings.routing.rules.length, 1);
    expect(roundTrip.settings.routing.rules.first.name, 'iran');
    expect(roundTrip.settings.geoDataConfig.providerId, 'chocolate4u');
  });

  test('RoutingRule parses v2rayN JSON format cleanly', () {
    final rule = RoutingRule.fromJson({
      'remarks': 'iran',
      'outboundTag': 'direct',
      'domain': ['geosite:ir'],
      'ip': ['geoip:ir'],
      'process': ['Telegram.exe'],
      'enabled': true,
    });
    expect(rule.name, 'iran');
    expect(rule.action, RoutingAction.direct);
    expect(rule.domains, ['geosite:ir']);
    expect(rule.ips, ['geoip:ir']);
    expect(rule.processes, ['Telegram.exe']);
    expect(rule.hasProcessRule, isTrue);
  });

  test('RoutingConfig.fromJson migrates legacy Block Ads and split Iran presets into one iran rule', () {
    final migrated = RoutingConfig.fromJson({
      'presetId': 'iran_direct',
      'domainStrategy': 'IPIfNonMatch',
      'finalAction': 'proxy',
      'rules': [
        {
          'id': 'preset-block-ads',
          'name': 'Block Ads',
          'enabled': true,
          'action': 'block',
          'domains': ['geosite:category-ads-all'],
          'systemPreset': true,
        },
        {
          'id': 'preset-iran-domains',
          'name': 'Iranian Websites (Direct)',
          'enabled': true,
          'action': 'direct',
          'domains': ['geosite:ir'],
          'systemPreset': true,
        },
        {
          'id': 'preset-iran-ips',
          'name': 'Iranian IPs & Banks (Direct)',
          'enabled': true,
          'action': 'direct',
          'ips': ['geoip:ir'],
          'systemPreset': true,
        },
        {
          'id': 'user-custom-1',
          'name': 'Work',
          'enabled': true,
          'action': 'direct',
          'domains': ['company.com'],
        },
      ],
    });

    expect(migrated.presetId, 'custom');
    expect(migrated.rules.length, 2);
    expect(migrated.rules[0].id, 'default-iran');
    expect(migrated.rules[0].name, 'iran');
    expect(migrated.rules[0].domains, ['geosite:ir']);
    expect(migrated.rules[0].ips, ['geoip:ir']);
    expect(migrated.rules[0].action, RoutingAction.direct);
    expect(migrated.rules[1].id, 'user-custom-1');
    expect(migrated.rules[1].name, 'Work');
  });

  testWidgets('RoutingPage shows unified iran rule, divided rule editor, VPN warning, and geo update', (
    WidgetTester tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(720, 820));
    addTearDown(() => tester.binding.setSurfaceSize(null));

    RoutingConfig routing = RoutingConfig.defaultIranDirect();
    GeoDataConfig geoCfg = const GeoDataConfig();
    TunnelMode mode = TunnelMode.localProxy;
    bool updatedGeo = false;

    await tester.pumpWidget(
      MaterialApp(
        theme: ChoriTheme.build(Brightness.dark),
        home: Scaffold(
          body: StatefulBuilder(
            builder: (context, setState) {
            return RoutingPage(
              routing: routing,
              geoDataConfig: geoCfg,
              geoStatus: const GeoDataStatus(
                hasGeoip: true,
                hasGeosite: true,
                geoipSize: 36324,
                geositeSize: 1941391,
                isSeededLite: true,
              ),
              currentMode: mode,
              onRoutingChanged: (next) => setState(() => routing = next),
              onGeoConfigChanged: (next) => setState(() => geoCfg = next),
              onUpdateGeoNow: () async {
                updatedGeo = true;
              },
              onFetchProcesses: () async => const [
                RunningProcess(name: 'Discord.exe', exePath: 'C:/Apps/Discord.exe'),
              ],
              onSwitchToVpnMode: () async => setState(() => mode = TunnelMode.tun),
              );
            },
          ),
        ),
      ),
    );

    expect(find.text('iran'), findsOneWidget);
    expect(find.text('Block Ads'), findsNothing);
    expect(find.text('Preset'), findsNothing);
    expect(find.byKey(const ValueKey('process_vpn_required_banner')), findsNothing);

    // Open Add Rule dialog and verify section order & removed chips
    await tester.tap(find.byKey(const ValueKey('add_routing_rule_button')));
    await tester.pumpAndSettle();

    expect(find.text('geosite:telegram'), findsNothing);
    expect(find.text('geosite:youtube'), findsNothing);
    expect(find.text('geosite:openai'), findsNothing);
    expect(find.text('bittorrent'), findsNothing);

    final domainY = tester.getTopLeft(find.byKey(const ValueKey('editor_section_domain'))).dy;
    final ipY = tester.getTopLeft(find.byKey(const ValueKey('editor_section_ip'))).dy;
    final portY = tester.getTopLeft(find.byKey(const ValueKey('editor_section_port'))).dy;
    final processY = tester.getTopLeft(find.byKey(const ValueKey('editor_section_process'))).dy;
    final protocolY = tester.getTopLeft(find.byKey(const ValueKey('editor_section_protocol'))).dy;
    expect(ipY, greaterThan(domainY));
    expect(portY, greaterThan(ipY));
    expect(processY, greaterThan(portY));
    expect(protocolY, greaterThan(processY));

    final procField = find.byKey(const ValueKey('rule_process_field'));
    await tester.ensureVisible(procField);
    if (Platform.isWindows || Platform.isLinux || Platform.isMacOS) {
      final pickBtn = find.byKey(const ValueKey('pick_process_button'));
      final procDesc = find.text(
        'Match app executable or folder path (like Proxifier)',
      );
      expect(
        tester.getTopLeft(pickBtn).dy,
        greaterThan(tester.getBottomLeft(procDesc).dy),
      );
      expect(
        tester.getBottomLeft(pickBtn).dy,
        lessThanOrEqualTo(tester.getTopLeft(procField).dy),
      );
    }
    expect(find.text('All'), findsOneWidget);
    expect(find.text('TCP & UDP'), findsNothing);
    await tester.enterText(procField, 'Discord.exe');
    await tester.tap(find.byKey(const ValueKey('save_routing_rule_button')));
    await tester.pumpAndSettle();

    expect(routing.hasEnabledProcessRules, isTrue);
    expect(routing.rules.first.processes, ['Discord.exe']);
    expect(find.text('VPN only'), findsOneWidget);
    expect(find.byKey(const ValueKey('process_vpn_required_banner')), findsOneWidget);

    // Verify card layout: [drag handle] [title] [badge] ... [toggle] and no arrow/trash icons on card.
    final rulesListFinder = find.byKey(const ValueKey('routing_rules_list'));
    expect(
      find.descendant(
        of: rulesListFinder,
        matching: find.byIcon(Icons.keyboard_arrow_up_rounded),
      ),
      findsNothing,
    );
    expect(
      find.descendant(
        of: rulesListFinder,
        matching: find.byIcon(Icons.keyboard_arrow_down_rounded),
      ),
      findsNothing,
    );
    expect(
      find.descendant(
        of: rulesListFinder,
        matching: find.byIcon(Icons.delete_outline_rounded),
      ),
      findsNothing,
    );

    final firstRule = routing.rules.first;
    final dragLeft = tester
        .getTopLeft(find.byKey(ValueKey('drag_rule_${firstRule.id}')))
        .dx;
    final titleFinder = find.text(firstRule.name);
    final titleRight = tester.getTopRight(titleFinder).dx;
    final badgeFinder = find.descendant(
      of: find.byKey(ValueKey('routing_rule_${firstRule.id}')),
      matching: find.text(firstRule.action.label.toUpperCase()),
    );
    final badgeLeft = tester.getTopLeft(badgeFinder).dx;
    final badgeRight = tester.getTopRight(badgeFinder).dx;
    final toggleLeft = tester
        .getTopLeft(find.byKey(ValueKey('toggle_rule_${firstRule.id}')))
        .dx;
    expect(dragLeft, lessThan(tester.getTopLeft(titleFinder).dx));
    expect(badgeLeft, greaterThan(titleRight));
    expect(toggleLeft, greaterThan(badgeRight));

    // Switching to System VPN clears the warning banner
    await tester.tap(find.text('Switch to VPN'));
    await tester.pumpAndSettle();
    expect(mode, TunnelMode.tun);
    expect(find.byKey(const ValueKey('process_vpn_required_banner')), findsNothing);

    // Drag first rule down past second rule to verify drag-and-drop reorder
    expect(routing.rules.length, 2);
    final secondRuleId = routing.rules[1].id;
    final secondRect = tester.getRect(
      find.byKey(ValueKey('routing_rule_$secondRuleId')),
    );
    final dragStart = tester.getCenter(
      find.byKey(ValueKey('drag_rule_${firstRule.id}')),
    );
    await tester.timedDragFrom(
      dragStart,
      Offset(0, secondRect.bottom - dragStart.dy + 12),
      const Duration(milliseconds: 300),
    );
    await tester.pumpAndSettle();
    expect(routing.rules[0].id, secondRuleId);
    expect(routing.rules[1].id, firstRule.id);

    // Tap existing rule -> editor shows Delete left of Cancel and Save Rule, and deletes it
    await tester.tap(find.byKey(ValueKey('routing_rule_${firstRule.id}')));
    await tester.pumpAndSettle();

    // Floating label on first input must not clip above the dialog scroll viewport.
    final scrollRect = tester.getRect(
      find.descendant(
        of: find.byType(Dialog),
        matching: find.byType(SingleChildScrollView),
      ),
    );
    final labelTop = tester.getTopLeft(find.text('Rule Name (optional)')).dy;
    expect(labelTop, greaterThanOrEqualTo(scrollRect.top));

    final deleteBtn = find.byKey(const ValueKey('delete_routing_rule_button'));
    final cancelBtn = find.text('Cancel');
    final saveBtn = find.byKey(const ValueKey('save_routing_rule_button'));
    expect(deleteBtn, findsOneWidget);
    expect(
      tester.getTopRight(deleteBtn).dx,
      lessThan(tester.getTopLeft(cancelBtn).dx),
    );
    expect(
      tester.getTopRight(cancelBtn).dx,
      lessThan(tester.getTopLeft(saveBtn).dx),
    );

    await tester.tap(deleteBtn);
    await tester.pumpAndSettle();
    expect(routing.rules.length, 1);
    expect(routing.rules.first.id, secondRuleId);

    // Scroll to Geo Databases section and click Update Now
    final updateBtn = find.byKey(const ValueKey('update_geodata_button'));
    await tester.ensureVisible(updateBtn);
    await tester.pumpAndSettle();
    await tester.tap(updateBtn);
    await tester.pumpAndSettle();
    expect(updatedGeo, isTrue);
  });

  testWidgets('RoutingPage uses transparent shell header without nested StatusLight', (
    WidgetTester tester,
  ) async {
    bool backed = false;
    await tester.pumpWidget(
      MaterialApp(
        theme: ChoriTheme.build(Brightness.dark),
        home: RoutingPage(
          routing: RoutingConfig.defaultIranDirect(),
          geoDataConfig: const GeoDataConfig(),
          geoStatus: const GeoDataStatus(hasGeoip: true, hasGeosite: true),
          currentMode: TunnelMode.tun,
          onBack: () => backed = true,
          onRoutingChanged: (_) {},
          onGeoConfigChanged: (_) {},
          onUpdateGeoNow: () async {},
          onFetchProcesses: () async => const [],
        ),
      ),
    );
    await tester.pump();

    expect(find.byKey(const ValueKey('routing_header')), findsOneWidget);
    expect(find.byType(StatusLight), findsNothing);
    await tester.tap(find.byKey(const ValueKey('routing_back_button')));
    await tester.pump();
    expect(backed, isTrue);
  });

  testWidgets('Builtin iran rule is locked against edit/delete and only toggles on/off', (
    WidgetTester tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(720, 820));
    addTearDown(() => tester.binding.setSurfaceSize(null));

    RoutingConfig routing = RoutingConfig.defaultIranDirect();

    await tester.pumpWidget(
      MaterialApp(
        theme: ChoriTheme.build(Brightness.dark),
        home: Scaffold(
          body: StatefulBuilder(
            builder: (context, setState) {
              return RoutingPage(
                routing: routing,
                geoDataConfig: const GeoDataConfig(),
                geoStatus: const GeoDataStatus(hasGeoip: true, hasGeosite: true),
                currentMode: TunnelMode.tun,
                onRoutingChanged: (next) => setState(() => routing = next),
                onGeoConfigChanged: (_) {},
                onUpdateGeoNow: () async {},
                onFetchProcesses: () async => const [],
              );
            },
          ),
        ),
      ),
    );

    expect(find.byKey(const ValueKey('lock_rule_default-iran')), findsOneWidget);
    expect(find.byKey(const ValueKey('drag_rule_default-iran')), findsNothing);

    // Uses the same locked layout as Local & Everything Else:
    // [Lock] [DIRECT] [iran / summary] [Switch]
    final iranRowFinder = find.byKey(const ValueKey('routing_rule_default-iran'));
    final lockLeft = tester
        .getTopLeft(find.byKey(const ValueKey('lock_rule_default-iran')))
        .dx;
    final badgeFinder = find.descendant(
      of: iranRowFinder,
      matching: find.text('DIRECT'),
    );
    final badgeRight = tester.getTopRight(badgeFinder).dx;
    final titleLeft = tester.getTopLeft(find.text('iran')).dx;
    final switchLeft = tester
        .getTopLeft(find.byKey(const ValueKey('toggle_rule_default-iran')))
        .dx;
    expect(lockLeft, lessThan(tester.getTopLeft(badgeFinder).dx));
    expect(badgeRight, lessThan(titleLeft));
    expect(titleLeft, lessThan(switchLeft));

    // Tapping the iran row does not open the edit/delete dialog.
    await tester.tap(find.byKey(const ValueKey('routing_rule_default-iran')));
    await tester.pumpAndSettle();
    expect(find.byType(Dialog), findsNothing);
    expect(find.byKey(const ValueKey('delete_routing_rule_button')), findsNothing);

    // Switch still toggles the iran rule off and back on.
    await tester.tap(find.byKey(const ValueKey('toggle_rule_default-iran')));
    await tester.pumpAndSettle();
    expect(routing.rules.length, 1);
    expect(routing.rules.first.id, kDefaultIranRuleId);
    expect(routing.rules.first.enabled, isFalse);

    await tester.tap(find.byKey(const ValueKey('toggle_rule_default-iran')));
    await tester.pumpAndSettle();
    expect(routing.rules.first.enabled, isTrue);
  });

  test('RoutingConfig.fromJson restores missing default-iran rule as disabled', () {
    final restored = RoutingConfig.fromJson({
      'presetId': 'custom',
      'domainStrategy': 'IPIfNonMatch',
      'finalAction': 'proxy',
      'rules': [
        {
          'id': 'user-1',
          'name': 'Work',
          'enabled': true,
          'action': 'direct',
          'domains': ['company.com'],
        },
      ],
    });

    expect(restored.rules.length, 2);
    expect(restored.rules[0].id, 'user-1');
    expect(restored.rules[1].id, kDefaultIranRuleId);
    expect(restored.rules[1].name, 'iran');
    expect(restored.rules[1].enabled, isFalse);
  });
}
