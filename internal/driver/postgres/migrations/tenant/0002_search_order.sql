-- A text a search row keeps whole is cut to 256 bytes at the start of a UTF-8 character, as
-- the archive now writes it: a longer value is not one the standard allows, and kept whole
-- it would pass the bound of the page token of every search sorted by its field.
UPDATE series_search SET
    modality = CASE WHEN octet_length(modality) > 256 THEN convert_from(substring(convert_to(modality, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(modality, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(modality, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(modality, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE modality END,
    modality_folded = CASE WHEN octet_length(modality_folded) > 256 THEN convert_from(substring(convert_to(modality_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(modality_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(modality_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(modality_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE modality_folded END,
    series_description = CASE WHEN octet_length(series_description) > 256 THEN convert_from(substring(convert_to(series_description, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(series_description, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(series_description, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(series_description, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE series_description END,
    series_description_folded = CASE WHEN octet_length(series_description_folded) > 256 THEN convert_from(substring(convert_to(series_description_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(series_description_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(series_description_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(series_description_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE series_description_folded END,
    protocol_name = CASE WHEN octet_length(protocol_name) > 256 THEN convert_from(substring(convert_to(protocol_name, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(protocol_name, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(protocol_name, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(protocol_name, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE protocol_name END,
    protocol_name_folded = CASE WHEN octet_length(protocol_name_folded) > 256 THEN convert_from(substring(convert_to(protocol_name_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(protocol_name_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(protocol_name_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(protocol_name_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE protocol_name_folded END,
    study_description = CASE WHEN octet_length(study_description) > 256 THEN convert_from(substring(convert_to(study_description, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(study_description, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(study_description, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(study_description, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE study_description END,
    study_description_folded = CASE WHEN octet_length(study_description_folded) > 256 THEN convert_from(substring(convert_to(study_description_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(study_description_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(study_description_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(study_description_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE study_description_folded END,
    body_part_examined = CASE WHEN octet_length(body_part_examined) > 256 THEN convert_from(substring(convert_to(body_part_examined, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(body_part_examined, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(body_part_examined, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(body_part_examined, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE body_part_examined END,
    body_part_examined_folded = CASE WHEN octet_length(body_part_examined_folded) > 256 THEN convert_from(substring(convert_to(body_part_examined_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(body_part_examined_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(body_part_examined_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(body_part_examined_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE body_part_examined_folded END,
    manufacturer = CASE WHEN octet_length(manufacturer) > 256 THEN convert_from(substring(convert_to(manufacturer, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(manufacturer, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(manufacturer, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(manufacturer, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE manufacturer END,
    manufacturer_folded = CASE WHEN octet_length(manufacturer_folded) > 256 THEN convert_from(substring(convert_to(manufacturer_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(manufacturer_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(manufacturer_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(manufacturer_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE manufacturer_folded END,
    manufacturer_model_name = CASE WHEN octet_length(manufacturer_model_name) > 256 THEN convert_from(substring(convert_to(manufacturer_model_name, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(manufacturer_model_name, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(manufacturer_model_name, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(manufacturer_model_name, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE manufacturer_model_name END,
    manufacturer_model_name_folded = CASE WHEN octet_length(manufacturer_model_name_folded) > 256 THEN convert_from(substring(convert_to(manufacturer_model_name_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(manufacturer_model_name_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(manufacturer_model_name_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(manufacturer_model_name_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE manufacturer_model_name_folded END,
    station_name = CASE WHEN octet_length(station_name) > 256 THEN convert_from(substring(convert_to(station_name, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(station_name, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(station_name, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(station_name, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE station_name END,
    station_name_folded = CASE WHEN octet_length(station_name_folded) > 256 THEN convert_from(substring(convert_to(station_name_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(station_name_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(station_name_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(station_name_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE station_name_folded END,
    sequence_name = CASE WHEN octet_length(sequence_name) > 256 THEN convert_from(substring(convert_to(sequence_name, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(sequence_name, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(sequence_name, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(sequence_name, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE sequence_name END,
    sequence_name_folded = CASE WHEN octet_length(sequence_name_folded) > 256 THEN convert_from(substring(convert_to(sequence_name_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(sequence_name_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(sequence_name_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(sequence_name_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE sequence_name_folded END,
    patient_sex = CASE WHEN octet_length(patient_sex) > 256 THEN convert_from(substring(convert_to(patient_sex, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(patient_sex, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(patient_sex, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(patient_sex, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE patient_sex END,
    patient_age = CASE WHEN octet_length(patient_age) > 256 THEN convert_from(substring(convert_to(patient_age, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(patient_age, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(patient_age, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(patient_age, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE patient_age END,
    patient_id = CASE WHEN octet_length(patient_id) > 256 THEN convert_from(substring(convert_to(patient_id, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(patient_id, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(patient_id, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(patient_id, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE patient_id END,
    patient_id_folded = CASE WHEN octet_length(patient_id_folded) > 256 THEN convert_from(substring(convert_to(patient_id_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(patient_id_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(patient_id_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(patient_id_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE patient_id_folded END,
    accession_number = CASE WHEN octet_length(accession_number) > 256 THEN convert_from(substring(convert_to(accession_number, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(accession_number, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(accession_number, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(accession_number, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE accession_number END,
    accession_number_folded = CASE WHEN octet_length(accession_number_folded) > 256 THEN convert_from(substring(convert_to(accession_number_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(accession_number_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(accession_number_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(accession_number_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE accession_number_folded END,
    study_id = CASE WHEN octet_length(study_id) > 256 THEN convert_from(substring(convert_to(study_id, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(study_id, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(study_id, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(study_id, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE study_id END,
    study_id_folded = CASE WHEN octet_length(study_id_folded) > 256 THEN convert_from(substring(convert_to(study_id_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(study_id_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(study_id_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(study_id_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE study_id_folded END
  WHERE octet_length(modality) > 256
     OR octet_length(modality_folded) > 256
     OR octet_length(series_description) > 256
     OR octet_length(series_description_folded) > 256
     OR octet_length(protocol_name) > 256
     OR octet_length(protocol_name_folded) > 256
     OR octet_length(study_description) > 256
     OR octet_length(study_description_folded) > 256
     OR octet_length(body_part_examined) > 256
     OR octet_length(body_part_examined_folded) > 256
     OR octet_length(manufacturer) > 256
     OR octet_length(manufacturer_folded) > 256
     OR octet_length(manufacturer_model_name) > 256
     OR octet_length(manufacturer_model_name_folded) > 256
     OR octet_length(station_name) > 256
     OR octet_length(station_name_folded) > 256
     OR octet_length(sequence_name) > 256
     OR octet_length(sequence_name_folded) > 256
     OR octet_length(patient_sex) > 256
     OR octet_length(patient_age) > 256
     OR octet_length(patient_id) > 256
     OR octet_length(patient_id_folded) > 256
     OR octet_length(accession_number) > 256
     OR octet_length(accession_number_folded) > 256
     OR octet_length(study_id) > 256
     OR octet_length(study_id_folded) > 256;
UPDATE hidden_series_search SET
    modality = CASE WHEN octet_length(modality) > 256 THEN convert_from(substring(convert_to(modality, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(modality, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(modality, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(modality, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE modality END,
    modality_folded = CASE WHEN octet_length(modality_folded) > 256 THEN convert_from(substring(convert_to(modality_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(modality_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(modality_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(modality_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE modality_folded END,
    series_description = CASE WHEN octet_length(series_description) > 256 THEN convert_from(substring(convert_to(series_description, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(series_description, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(series_description, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(series_description, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE series_description END,
    series_description_folded = CASE WHEN octet_length(series_description_folded) > 256 THEN convert_from(substring(convert_to(series_description_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(series_description_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(series_description_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(series_description_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE series_description_folded END,
    protocol_name = CASE WHEN octet_length(protocol_name) > 256 THEN convert_from(substring(convert_to(protocol_name, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(protocol_name, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(protocol_name, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(protocol_name, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE protocol_name END,
    protocol_name_folded = CASE WHEN octet_length(protocol_name_folded) > 256 THEN convert_from(substring(convert_to(protocol_name_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(protocol_name_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(protocol_name_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(protocol_name_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE protocol_name_folded END,
    study_description = CASE WHEN octet_length(study_description) > 256 THEN convert_from(substring(convert_to(study_description, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(study_description, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(study_description, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(study_description, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE study_description END,
    study_description_folded = CASE WHEN octet_length(study_description_folded) > 256 THEN convert_from(substring(convert_to(study_description_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(study_description_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(study_description_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(study_description_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE study_description_folded END,
    body_part_examined = CASE WHEN octet_length(body_part_examined) > 256 THEN convert_from(substring(convert_to(body_part_examined, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(body_part_examined, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(body_part_examined, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(body_part_examined, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE body_part_examined END,
    body_part_examined_folded = CASE WHEN octet_length(body_part_examined_folded) > 256 THEN convert_from(substring(convert_to(body_part_examined_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(body_part_examined_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(body_part_examined_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(body_part_examined_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE body_part_examined_folded END,
    manufacturer = CASE WHEN octet_length(manufacturer) > 256 THEN convert_from(substring(convert_to(manufacturer, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(manufacturer, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(manufacturer, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(manufacturer, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE manufacturer END,
    manufacturer_folded = CASE WHEN octet_length(manufacturer_folded) > 256 THEN convert_from(substring(convert_to(manufacturer_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(manufacturer_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(manufacturer_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(manufacturer_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE manufacturer_folded END,
    manufacturer_model_name = CASE WHEN octet_length(manufacturer_model_name) > 256 THEN convert_from(substring(convert_to(manufacturer_model_name, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(manufacturer_model_name, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(manufacturer_model_name, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(manufacturer_model_name, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE manufacturer_model_name END,
    manufacturer_model_name_folded = CASE WHEN octet_length(manufacturer_model_name_folded) > 256 THEN convert_from(substring(convert_to(manufacturer_model_name_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(manufacturer_model_name_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(manufacturer_model_name_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(manufacturer_model_name_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE manufacturer_model_name_folded END,
    station_name = CASE WHEN octet_length(station_name) > 256 THEN convert_from(substring(convert_to(station_name, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(station_name, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(station_name, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(station_name, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE station_name END,
    station_name_folded = CASE WHEN octet_length(station_name_folded) > 256 THEN convert_from(substring(convert_to(station_name_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(station_name_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(station_name_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(station_name_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE station_name_folded END,
    sequence_name = CASE WHEN octet_length(sequence_name) > 256 THEN convert_from(substring(convert_to(sequence_name, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(sequence_name, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(sequence_name, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(sequence_name, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE sequence_name END,
    sequence_name_folded = CASE WHEN octet_length(sequence_name_folded) > 256 THEN convert_from(substring(convert_to(sequence_name_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(sequence_name_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(sequence_name_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(sequence_name_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE sequence_name_folded END,
    patient_sex = CASE WHEN octet_length(patient_sex) > 256 THEN convert_from(substring(convert_to(patient_sex, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(patient_sex, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(patient_sex, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(patient_sex, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE patient_sex END,
    patient_age = CASE WHEN octet_length(patient_age) > 256 THEN convert_from(substring(convert_to(patient_age, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(patient_age, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(patient_age, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(patient_age, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE patient_age END,
    patient_id = CASE WHEN octet_length(patient_id) > 256 THEN convert_from(substring(convert_to(patient_id, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(patient_id, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(patient_id, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(patient_id, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE patient_id END,
    patient_id_folded = CASE WHEN octet_length(patient_id_folded) > 256 THEN convert_from(substring(convert_to(patient_id_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(patient_id_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(patient_id_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(patient_id_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE patient_id_folded END,
    accession_number = CASE WHEN octet_length(accession_number) > 256 THEN convert_from(substring(convert_to(accession_number, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(accession_number, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(accession_number, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(accession_number, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE accession_number END,
    accession_number_folded = CASE WHEN octet_length(accession_number_folded) > 256 THEN convert_from(substring(convert_to(accession_number_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(accession_number_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(accession_number_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(accession_number_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE accession_number_folded END,
    study_id = CASE WHEN octet_length(study_id) > 256 THEN convert_from(substring(convert_to(study_id, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(study_id, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(study_id, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(study_id, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE study_id END,
    study_id_folded = CASE WHEN octet_length(study_id_folded) > 256 THEN convert_from(substring(convert_to(study_id_folded, 'UTF8') FROM 1 FOR CASE WHEN get_byte(convert_to(study_id_folded, 'UTF8'), 256) NOT BETWEEN 128 AND 191 THEN 256 WHEN get_byte(convert_to(study_id_folded, 'UTF8'), 255) NOT BETWEEN 128 AND 191 THEN 255 WHEN get_byte(convert_to(study_id_folded, 'UTF8'), 254) NOT BETWEEN 128 AND 191 THEN 254 ELSE 253 END), 'UTF8') ELSE study_id_folded END
  WHERE octet_length(modality) > 256
     OR octet_length(modality_folded) > 256
     OR octet_length(series_description) > 256
     OR octet_length(series_description_folded) > 256
     OR octet_length(protocol_name) > 256
     OR octet_length(protocol_name_folded) > 256
     OR octet_length(study_description) > 256
     OR octet_length(study_description_folded) > 256
     OR octet_length(body_part_examined) > 256
     OR octet_length(body_part_examined_folded) > 256
     OR octet_length(manufacturer) > 256
     OR octet_length(manufacturer_folded) > 256
     OR octet_length(manufacturer_model_name) > 256
     OR octet_length(manufacturer_model_name_folded) > 256
     OR octet_length(station_name) > 256
     OR octet_length(station_name_folded) > 256
     OR octet_length(sequence_name) > 256
     OR octet_length(sequence_name_folded) > 256
     OR octet_length(patient_sex) > 256
     OR octet_length(patient_age) > 256
     OR octet_length(patient_id) > 256
     OR octet_length(patient_id_folded) > 256
     OR octet_length(accession_number) > 256
     OR octet_length(accession_number_folded) > 256
     OR octet_length(study_id) > 256
     OR octet_length(study_id_folded) > 256;
--
-- A search of series reads the moment each was first archived through its view, so a search
-- sorted by it walks the catalog's series_by_created and joins the series' row by its key.
DROP VIEW series_search_view;
CREATE VIEW series_search_view AS SELECT ss.series_id, s.study_id AS parent_study_id, se.patient_id AS parent_patient_id, s.series_uid AS series_uid,
    s.label AS label, s.folded AS label_folded,
    ss.source_uid, ss.modality, ss.modality_folded, ss.series_description, ss.series_description_folded, ss.series_number, ss.protocol_name, ss.protocol_name_folded, ss.study_description, ss.study_description_folded, ss.body_part_examined, ss.body_part_examined_folded, ss.manufacturer, ss.manufacturer_folded, ss.manufacturer_model_name, ss.manufacturer_model_name_folded, ss.station_name, ss.station_name_folded, ss.sequence_name, ss.sequence_name_folded, ss.patient_sex, ss.patient_age, ss.magnetic_field_strength, ss.slice_thickness, ss.repetition_time, ss.echo_time, ss.flip_angle, ss.acquisition_date, ss.acquisition_date_time, ss.patient_id, ss.patient_id_folded, ss.accession_number, ss.accession_number_folded, ss.study_id, ss.study_id_folded, ss.study_time, s.created AS created, s.id AS catalog_id
    FROM series_search AS ss LEFT JOIN series AS s ON s.id = ss.series_id LEFT JOIN studies AS se ON se.id = s.study_id;
--
-- The indexes a search sorted by one field walks: each gives the rows in the order of the
-- field's column and then the row's id, read forward for an ascending order and backward
-- for a descending one, so a page costs the same whatever the tenant's size.
--
-- A Postgres btree on the column alone keeps the rows of one value in no order of id, so
-- each is made again as (column, id) under its own name; it serves every comparison the
-- one-column index served.
DROP INDEX studies_by_folded_label;
CREATE INDEX studies_by_folded_label ON studies (folded, id);
DROP INDEX series_search_modality_folded;
CREATE INDEX series_search_modality_folded ON series_search (modality_folded, series_id);
DROP INDEX series_search_series_description_folded;
CREATE INDEX series_search_series_description_folded ON series_search (series_description_folded, series_id);
DROP INDEX series_search_series_number;
CREATE INDEX series_search_series_number ON series_search (series_number, series_id);
DROP INDEX series_search_protocol_name_folded;
CREATE INDEX series_search_protocol_name_folded ON series_search (protocol_name_folded, series_id);
DROP INDEX series_search_study_description_folded;
CREATE INDEX series_search_study_description_folded ON series_search (study_description_folded, series_id);
DROP INDEX series_search_body_part_examined_folded;
CREATE INDEX series_search_body_part_examined_folded ON series_search (body_part_examined_folded, series_id);
DROP INDEX series_search_manufacturer_folded;
CREATE INDEX series_search_manufacturer_folded ON series_search (manufacturer_folded, series_id);
DROP INDEX series_search_manufacturer_model_name_folded;
CREATE INDEX series_search_manufacturer_model_name_folded ON series_search (manufacturer_model_name_folded, series_id);
DROP INDEX series_search_station_name_folded;
CREATE INDEX series_search_station_name_folded ON series_search (station_name_folded, series_id);
DROP INDEX series_search_sequence_name_folded;
CREATE INDEX series_search_sequence_name_folded ON series_search (sequence_name_folded, series_id);
DROP INDEX series_search_patient_sex;
CREATE INDEX series_search_patient_sex ON series_search (patient_sex, series_id);
DROP INDEX series_search_patient_age;
CREATE INDEX series_search_patient_age ON series_search (patient_age, series_id);
DROP INDEX series_search_magnetic_field_strength;
CREATE INDEX series_search_magnetic_field_strength ON series_search (magnetic_field_strength, series_id);
DROP INDEX series_search_slice_thickness;
CREATE INDEX series_search_slice_thickness ON series_search (slice_thickness, series_id);
DROP INDEX series_search_repetition_time;
CREATE INDEX series_search_repetition_time ON series_search (repetition_time, series_id);
DROP INDEX series_search_echo_time;
CREATE INDEX series_search_echo_time ON series_search (echo_time, series_id);
DROP INDEX series_search_flip_angle;
CREATE INDEX series_search_flip_angle ON series_search (flip_angle, series_id);
DROP INDEX series_search_acquisition_date;
CREATE INDEX series_search_acquisition_date ON series_search (acquisition_date, series_id);
DROP INDEX series_search_acquisition_date_time;
CREATE INDEX series_search_acquisition_date_time ON series_search (acquisition_date_time, series_id);
DROP INDEX series_search_patient_id_folded;
CREATE INDEX series_search_patient_id_folded ON series_search (patient_id_folded, series_id);
DROP INDEX series_search_accession_number_folded;
CREATE INDEX series_search_accession_number_folded ON series_search (accession_number_folded, series_id);
DROP INDEX series_search_study_id_folded;
CREATE INDEX series_search_study_id_folded ON series_search (study_id_folded, series_id);
DROP INDEX series_search_study_time;
CREATE INDEX series_search_study_time ON series_search (study_time, series_id);
