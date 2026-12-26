# 206 · Uganda's census sub-regions

Edwin asked on 26 December 2026 for this to be prepared, and the same day chose
to switch Uganda **when the new app launches**, after a backup and a check of
what will move. **It has not been applied to the live database**, and is not to
be before that. It was tried only on made-up data.

## What changes

Edify groups Uganda's 136 districts into the ten sub-regions of the Uganda
Bureau of Statistics (UBOS) household surveys. The 2024 census uses seventeen.
91 districts move to a differently named group and 45 stay. No district changes
region, and all 136 are placed once.

| Region | Census sub-region | Districts | Was |
| --- | --- | --- | --- |
| Central | Buganda | Buikwe, Bukomansimbi, Butambala, Buvuma, Gomba, Kalangala, Kalungu, Kassanda, Kayunga, Kiboga, Kyankwanzi, Kyotera, Luwero, Lwengo, Lyantonde, Masaka, Mityana, Mpigi, Mubende, Mukono, Nakaseke, Nakasongola, Rakai, Ssembabule, Wakiso | Central |
| Central | Kampala | Kampala | Central |
| Eastern | Busoga | Bugiri, Bugweri, Buyende, Iganga, Jinja, Kaliro, Kamuli, Luuka, Mayuge, Namayingo, Namutumba | East Central |
| Eastern | Bugisu | Bududa, Bulambuli, Manafwa, Mbale, Namisindwa, Sironko | Elgon |
| Eastern | Bukedi | Budaka, Busia, Butaleja, Butebo, Kibuku, Pallisa, Tororo | East Central, Teso |
| Eastern | Teso | Amuria, Bukedea, Kaberamaido, Kalaki, Kapelebyong, Katakwi, Kumi, Ngora, Serere, Soroti | Teso |
| Eastern | Sebei | Bukwo, Kapchorwa, Kween | Elgon |
| Northern | Acholi | Agago, Amuru, Gulu, Kitgum, Lamwo, Nwoya, Omoro, Pader | Acholi |
| Northern | Lango | Alebtong, Amolatar, Apac, Dokolo, Kole, Kwania, Lira, Otuke, Oyam | Lango |
| Northern | Madi | Adjumani, Moyo, Obongi | West Nile |
| Northern | West Nile | Arua, Koboko, Madi Okollo, Maracha, Nebbi, Pakwach, Terego, Yumbe, Zombo | West Nile |
| Northern | Karamoja | Abim, Amudat, Kaabong, Karenga, Kotido, Moroto, Nabilatuk, Nakapiripirit, Napak | Karamoja |
| Western | Ankole | Buhweju, Bushenyi, Ibanda, Isingiro, Kazo, Kiruhura, Mbarara, Mitooma, Ntungamo, Rubirizi, Rwampara, Sheema | South Western |
| Western | Kigezi | Kabale, Kanungu, Kisoro, Rubanda, Rukiga, Rukungiri | South Western |
| Western | Bunyoro | Buliisa, Hoima, Kagadi, Kakumiro, Kibaale, Kikuube, Kiryandongo, Masindi | Western |
| Western | Tooro | Bunyangabu, Kabarole, Kamwenge, Kitagwenda, Kyegegwa, Kyenjojo | Western |
| Western | Rwenzori | Bundibugyo, Kasese, Ntoroko | Western |

UBOS calls the Mbale area Bugisu, not Elgon. Kampala is a group of its own. A
city counts with the district it was cut from, as elsewhere in Edify.

Source: the UBOS 2024 census map (https://statistics.ubos.org/nphc/map), held in
`data/geography/uganda_subcounty_registry_ubos_nphc2024_live.json`; a test
compares every district with it. It was also read against the profile report UBOS
published for each sub-region, except Buganda's, whose file would not open.

## How

    python manage.py regroup_sub_regions --to census            # shows, changes nothing
    python manage.py regroup_sub_regions --to census --apply    # makes the change
    python manage.py regroup_sub_regions --to survey --apply    # goes back

- It is one transaction: all of it or none.
- It changes `sub_region`, `district.sub_region_id`, and `school.sub_region_id`
  where a school holds its own copy, deleted schools included. Nothing else is
  written. Region, district and school ids stay, so records stay where they are.
- West Nile, Acholi, Lango, Karamoja and Teso keep their ids. Emptied groups are
  removed. Going back gives the ten groups new ids, so a saved link to one of the
  five removed groups stops working either way.
- It stops, having changed nothing, if a district is not one of the 136, if a
  school has a sub-region but no district, or if the country registry
  (`country_registry.admin_unit`) already holds the sub-regions.
- The first form does the change and takes it back, so it too holds the district
  and sub-region tables for the few moments it runs.
- The geography import and `sync_sub_regions` keep to whichever grouping they
  find, so neither undoes the change. A new Uganda database starts with the ten.

Both maps took a district's sub-region from the outlines file. They now take it
from the database, in the new app and in the present one, so they follow either
grouping. The new names were checked for overlaps at phone, tablet and desktop
widths. The present app keeps a map for up to five minutes.

## On the live database, at the launch

1. This code must be live first: without it the maps would still draw the ten.
2. Do it before the country registry is filled.
3. Take a backup.
4. Run the first form and read the list. More or fewer than 91 moves means the live
   districts differ from the list here: stop and look.
5. Run it with `--apply`, then open the map.

Figures by sub-region for past years are worked out from today's grouping, so
they change too. Reports already downloaded keep the old names.
