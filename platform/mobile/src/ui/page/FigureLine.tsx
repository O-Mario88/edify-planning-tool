import { StyleSheet, Text, View, type StyleProp, type TextStyle } from 'react-native';

import { fonts } from '../../theme';
import { figureLine } from './figureFacts';

/** Several figures on a line, each a fact of its own; any other text as it is. */
export function FigureLine({ text, style }: { text: string; style: StyleProp<TextStyle> }) {
  const facts = figureLine(text);
  if (!facts) return <Text style={style}>{text}</Text>;
  return (
    <View style={styles.line} accessible accessibilityLabel={text}>
      {facts.map((fact, index) => (
        <Text key={index} style={style}>
          {fact.map((part, at) => (part.figure ? <Text key={at} style={styles.figure}>{part.text}</Text> : part.text))}
        </Text>
      ))}
    </View>
  );
}

const styles = StyleSheet.create({
  line: { flexDirection: 'row', flexWrap: 'wrap', columnGap: 16, rowGap: 4 },
  figure: { fontFamily: fonts.bold, fontVariant: ['tabular-nums'] },
});
