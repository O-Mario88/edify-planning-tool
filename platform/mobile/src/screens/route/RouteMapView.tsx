/**
 * The route map in the app: the keyless map page (routeMapHtml) in a
 * WebView. The app hands it the pins; a tapped pin comes back by id.
 */
import { useEffect, useMemo, useRef, useState } from 'react';
import type { ComponentType, Ref } from 'react';
import { StyleSheet, Text, View } from 'react-native';
import type { StyleProp, ViewStyle } from 'react-native';
import { WebView } from 'react-native-webview';

import { fonts } from '../../theme';
import { mapHtml } from './routeMapHtml';
import type { MapScene } from './routeMapHtml';

/** The WebView props the map uses (the library's own typing collapses to
 * never under this React Native; these are its documented props). */
interface MapWebViewHandle {
  injectJavaScript: (script: string) => void;
}
interface MapWebViewProps {
  ref?: Ref<MapWebViewHandle>;
  source: { html: string; baseUrl: string };
  originWhitelist: string[];
  onMessage: (event: { nativeEvent: { data: string } }) => void;
  javaScriptEnabled: boolean;
  scrollEnabled: boolean;
  style: StyleProp<ViewStyle>;
}
const MapWebView = WebView as unknown as ComponentType<MapWebViewProps>;

const GIVE_UP_MS = 15_000;

export interface RouteMapViewProps {
  readonly scene: MapScene;
  readonly onSelect: (id: string) => void;
  /** Where the same things are when the map cannot load, on a page that has them. */
  readonly otherwise?: string;
  /** The map's own height, for a box that grows with the words under it; without it the map fills its box. */
  readonly height?: number;
}

export function RouteMapView({ scene, onSelect, otherwise = '', height }: RouteMapViewProps) {
  const ref = useRef<MapWebViewHandle>(null);
  const [isReady, setIsReady] = useState(false);
  const [hasFailed, setHasFailed] = useState(false);
  /** The pins are drawn but no map came behind them. */
  const [isBare, setIsBare] = useState(false);
  const html = useMemo(() => mapHtml(), []);
  const latest = useRef(scene);

  // The page asks for the scene each time it (re)loads; a new scene is sent as it comes.
  const send = (next: MapScene) => ref.current?.injectJavaScript(`window.edifyRender(${JSON.stringify(JSON.stringify(next))}); true;`);
  useEffect(() => {
    latest.current = scene;
    if (isReady) send(scene);
  }, [isReady, scene]);

  // With no signal the map's parts can take minutes to give up.
  useEffect(() => {
    if (isReady) return undefined;
    const timer = setTimeout(() => setHasFailed(true), GIVE_UP_MS);
    return () => clearTimeout(timer);
  }, [isReady]);

  function handleMessage(event: { nativeEvent: { data: string } }) {
    let message: { type?: string; id?: string } = {};
    try {
      message = JSON.parse(event.nativeEvent.data);
    } catch {
      return;
    }
    if (message.type === 'ready') {
      setIsReady(true);
      setHasFailed(false);
      send(latest.current);
    }
    if (message.type === 'failed') setHasFailed(true);
    if (message.type === 'bare') setIsBare(true);
    if (message.type === 'drawn') setIsBare(false);
    if (message.type === 'select' && message.id) onSelect(message.id);
  }

  return (
    <View style={height === undefined ? styles.box : styles.own} accessibilityLabel="Route map">
      <View style={height === undefined ? styles.fill : { height }}>
        <MapWebView
          ref={ref}
          source={{ html, baseUrl: 'https://localhost/' }}
          originWhitelist={['https://*']}
          onMessage={handleMessage}
          javaScriptEnabled
          scrollEnabled={false}
          style={styles.web}
        />
        {!isReady ? (
          <View style={styles.cover} pointerEvents="none">
            <Text style={styles.note} accessibilityLiveRegion="polite">
              {hasFailed ? `The map could not load. It needs a connection.${otherwise ? ` ${otherwise}` : ''}` : 'Loading the map…'}
            </Text>
          </View>
        ) : null}
      </View>
      {isReady && isBare ? (
        <Text style={styles.bare} accessibilityLiveRegion="polite">
          The pins are right. The map behind them needs a connection.
        </Text>
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  box: { flex: 1, overflow: 'hidden' },
  own: { overflow: 'hidden' },
  fill: { flex: 1 },
  web: { flex: 1, backgroundColor: '#eef2f3' },
  cover: { position: 'absolute', top: 0, right: 0, bottom: 0, left: 0, alignItems: 'center', justifyContent: 'center', padding: 24, backgroundColor: '#eef2f3' },
  // Under the map, so that it covers no pin, name or button.
  bare: { paddingHorizontal: 12, paddingVertical: 8, backgroundColor: '#ffffff', fontFamily: fonts.medium, fontSize: 13, lineHeight: 18, color: '#334155', textAlign: 'center' },
  note: { fontFamily: fonts.medium, fontSize: 14, lineHeight: 20, color: '#334155', textAlign: 'center' },
});
