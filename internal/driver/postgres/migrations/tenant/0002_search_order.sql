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
