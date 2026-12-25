/**
 * A drawer's file field on a phone: one PDF or photo, chosen from the phone.
 * It is held here and sent just before the save that uses it, so a form
 * filled in with no signal keeps its file too.
 */
import * as DocumentPicker from 'expo-document-picker';
import { Paperclip } from 'lucide-react-native';
import { createContext, useContext, useState } from 'react';
import { Pressable, StyleSheet, Text } from 'react-native';

import type { DrawerField } from '../gen/edify/screens/v1/form_pb';
import type { FormFile } from '../offline/store';
import { fonts, radius, useTheme } from '../theme';

/** As the gateway's own limit for evidence. */
const MAX_FILE_BYTES = 5 * 1024 * 1024;

/** Where a chosen file is held: the open drawer or form. */
export const FileContext = createContext<(file: FormFile) => void>(() => undefined);

/** The files with one field's replaced. */
export function withFile(files: readonly FormFile[], file: FormFile): FormFile[] {
  return [...files.filter((f) => f.field !== file.field), file];
}

export function FileField({ field, value, onChange }: { readonly field: DrawerField; readonly value: string; readonly onChange: (value: string) => void }) {
  const { colors } = useTheme();
  const hold = useContext(FileContext);
  const [error, setError] = useState('');

  async function pick() {
    setError('');
    try {
      const result = await DocumentPicker.getDocumentAsync({ type: ['application/pdf', 'image/jpeg', 'image/png'], copyToCacheDirectory: true });
      const asset = result.canceled ? undefined : result.assets[0];
      if (!asset) return;
      const bytes = new Uint8Array(await (await fetch(asset.uri)).arrayBuffer());
      if (bytes.length > MAX_FILE_BYTES) {
        setError('Files must be 5 MB or smaller.');
        return;
      }
      hold({ field: field.name, name: asset.name, mimeType: asset.mimeType ?? 'application/octet-stream', bytes, purpose: field.filePurpose });
      onChange(asset.name);
    } catch {
      setError('The file could not be read. Choose it again.');
    }
  }

  return (
    <>
      <Pressable
        onPress={() => void pick()}
        disabled={field.readOnly}
        accessibilityRole="button"
        accessibilityLabel={value ? `${field.label}: ${value}` : `Choose a file for ${field.label}`}
        style={[styles.button, { borderColor: colors.fieldBorder, backgroundColor: colors.surface }]}
      >
        <Paperclip size={16} color={colors.link} />
        <Text style={[styles.text, { color: colors.link }]} numberOfLines={1}>
          {value || 'Choose a PDF or photo'}
        </Text>
      </Pressable>
      {error ? <Text style={[styles.error, { color: colors.danger }]} accessibilityRole="alert">{error}</Text> : null}
    </>
  );
}

const styles = StyleSheet.create({
  button: { flexDirection: 'row', alignItems: 'center', gap: 8, borderWidth: 1, borderStyle: 'dashed', borderRadius: radius.sm, paddingHorizontal: 12, minHeight: 44 },
  text: { fontFamily: fonts.semibold, fontSize: 13, flexShrink: 1 },
  error: { fontFamily: fonts.medium, fontSize: 12 },
});
